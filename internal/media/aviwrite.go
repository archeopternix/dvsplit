package media

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"hash"
	"io"
	"math"
	"os"
	"path/filepath"
	"slices"

	"github.com/archeopternix/gompeg/avi"
)

// OutputPlan retains selected source intervals rather than serialized media.
// Its source must remain open and unchanged until Export completes.
type OutputPlan struct {
	source    *Source
	packets   []packetRef
	lengths   []int64
	final     bool
	transport *transportPlan
	Cut       *CutInfo
}

// Plan validates writer configuration and selects complete frames and PCM blocks
// without creating files or serializing AVI headers, media, or indexes.
func (a *Source) Plan(start, end int64) (*OutputPlan, error) {
	if !a.retain {
		return nil, fmt.Errorf("writer requires retained packet references")
	}
	if a.transport != nil {
		return a.planTransport(start, end)
	}
	if start < 0 || end <= start || end > a.inspection.Frames {
		return nil, fmt.Errorf("invalid output frame interval [%d, %d)", start, end)
	}
	if err := a.ctx.Err(); err != nil {
		return nil, fmt.Errorf("output configuration: %w", err)
	}
	// A readable source can have stream start or preroll values the writer
	// cannot reproduce. Catch these during scan as well as split.
	if err := avi.ValidateWriterConfig(avi.WriterConfig{Header: a.header}); err != nil {
		return nil, fmt.Errorf("output configuration: %w", err)
	}
	p := &OutputPlan{source: a, lengths: make([]int64, len(a.header.Streams)), final: end == a.inspection.Frames}
	starts, ends := make([]int64, len(p.lengths)), make([]int64, len(p.lengths))
	video := a.summary.VideoStream
	starts[video], ends[video] = start, end
	for _, id := range a.summary.AudioStreams {
		s := a.header.Streams[id]
		var err error
		starts[id], ends[id], err = avi.PCMRange(start, end, a.inspection.Frames, a.inspection.Samples[id],
			binary.LittleEndian.Uint32(s.Format[4:]), a.header.Streams[video].Rate, a.header.Streams[video].Scale)
		if err != nil {
			return nil, fmt.Errorf("audio stream %02d: %w", id, err)
		}
	}
	for id := range p.lengths {
		p.lengths[id] = ends[id] - starts[id]
		if p.lengths[id] <= 0 || p.lengths[id] > math.MaxUint32 {
			return nil, fmt.Errorf("stream %02d: output length is empty or exceeds AVI capacity", id)
		}
	}
	confirmed := false
	counts := make([]int64, len(p.lengths))
	for _, packet := range a.packets {
		if err := a.ctx.Err(); err != nil {
			return nil, err
		}
		first := max(packet.position, starts[packet.stream])
		last := min(packet.position+packet.duration, ends[packet.stream])
		if first >= last {
			continue
		}
		unit := packet.size / packet.duration
		packet.offset += (first - packet.position) * unit
		packet.size, packet.position, packet.duration = (last-first)*unit, first, last-first
		p.packets = append(p.packets, packet)
		counts[packet.stream] += packet.duration
		confirmed = confirmed || packet.confirmed
	}
	if !confirmed || !slices.Equal(counts, p.lengths) {
		return nil, fmt.Errorf("output interval lacks complete streams or VAUX-confirmed DV25 frames")
	}
	return p, nil
}

func (p *OutputPlan) write(ctx context.Context, f *os.File) ([][]byte, int64, error) {
	if p.transport != nil {
		return p.writeTransport(ctx, f)
	}
	w, err := avi.NewWriter(ctx, f, avi.WriterConfig{Header: p.source.header})
	if err != nil {
		return nil, 0, err
	}
	hashes := make([]hash.Hash, len(p.lengths))
	for id := range hashes {
		hashes[id] = sha256.New()
	}
	buffer := make([]byte, avi.MaxPacketSize)
	for _, packet := range p.packets {
		if err := ctx.Err(); err != nil {
			return nil, 0, err
		}
		data := buffer[:packet.size]
		if _, err := p.source.f.ReadAt(data, packet.offset); err != nil {
			return nil, 0, fmt.Errorf("read source packet at %d: %w", packet.offset, err)
		}
		_, _ = hashes[packet.stream].Write(data)
		if err := w.Write(avi.Packet{Stream: packet.stream, Offset: packet.offset, Position: packet.position, Duration: packet.duration, Data: data}); err != nil {
			return nil, 0, err
		}
	}
	if err := w.Close(); err != nil {
		return nil, 0, err
	}
	digests := make([][]byte, len(hashes))
	for id, h := range hashes {
		digests[id] = h.Sum(nil)
	}
	return digests, w.Size(), nil
}

func (p *OutputPlan) verify(ctx context.Context, f *os.File, digests [][]byte, size int64) error {
	if p.transport != nil {
		return p.verifyTransport(ctx, f, digests, size)
	}
	info, err := f.Stat()
	if err != nil {
		return err
	}
	if info.Size() != size {
		return fmt.Errorf("output size differs from finalized writer size")
	}
	r, err := avi.NewReader(ctx, f, size)
	if err != nil {
		return fmt.Errorf("read completed output: %w", err)
	}
	defer r.Close()
	// avih counts the first RIFF's video frames in OpenDML. Packet offsets let
	// us verify that count without retaining or recreating a segment layout.
	var riff [8]byte
	if _, err := f.ReadAt(riff[:], 0); err != nil {
		return err
	}
	firstEnd := 8 + int64(binary.LittleEndian.Uint32(riff[4:]))
	firstFrames := uint32(0)
	video := p.source.summary.VideoStream
	counts := make([]int64, len(p.lengths))
	largest := make([]uint32, len(p.lengths))
	hashes := make([]hash.Hash, len(p.lengths))
	for id := range hashes {
		hashes[id] = sha256.New()
	}
	n := 0
	for {
		packet, err := r.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return fmt.Errorf("read completed output: %w", err)
		}
		if n >= len(p.packets) {
			return fmt.Errorf("output has unexpected media packets")
		}
		want := p.packets[n]
		if packet.Stream != want.stream || int64(len(packet.Data)) != want.size || packet.Duration != want.duration || packet.Position != counts[packet.Stream] {
			return fmt.Errorf("output packet %d order, size, or timing differs", n)
		}
		counts[packet.Stream] += packet.Duration
		largest[packet.Stream] = max(largest[packet.Stream], uint32(len(packet.Data)))
		_, _ = hashes[packet.Stream].Write(packet.Data)
		if packet.Stream == video && packet.Offset < firstEnd {
			firstFrames++
		}
		n++
	}
	inspection := r.Inspection()
	if !inspection.Complete || inspection.IndexStatus != avi.IndexValid || inspection.SuppressedDiagnostics != 0 {
		return fmt.Errorf("output index/diagnostic validation failed: %s, %v, %d suppressed", inspection.IndexStatus, inspection.Diagnostics, inspection.SuppressedDiagnostics)
	}
	// Only the final interval can inherit a PCM endpoint discrepancy. Exact
	// planned sample counts and payload hashes are still checked below.
	for _, d := range inspection.Diagnostics {
		if !p.final || d.Code != "pcm_duration" || !slices.ContainsFunc(p.source.inspection.Diagnostics, func(src avi.Diagnostic) bool {
			return src.Code == d.Code && src.Stream == d.Stream
		}) {
			return fmt.Errorf("unexpected output diagnostic: %v", d)
		}
	}
	if n != len(p.packets) || !slices.Equal(counts, p.lengths) || inspection.Frames != p.lengths[video] || inspection.Profile != p.source.inspection.Profile || inspection.DVType != p.source.inspection.DVType {
		return fmt.Errorf("output format or stream lengths differ")
	}
	for id, h := range hashes {
		if !bytes.Equal(h.Sum(nil), digests[id]) {
			return fmt.Errorf("output stream %02d payload SHA-256 differs", id)
		}
		if id != video && inspection.Samples[id] != p.lengths[id] {
			return fmt.Errorf("output audio sample count differs")
		}
	}
	actual := r.Header()
	want := p.source.header
	main := bytes.Clone(want.Main)
	le := binary.LittleEndian
	v := want.Streams[video]
	le.PutUint32(main, uint32((uint64(v.Scale)*1000000+uint64(v.Rate)/2)/uint64(v.Rate)))
	le.PutUint32(main[12:], 0x810|le.Uint32(main[12:])&0x100)
	le.PutUint32(main[16:], firstFrames)
	le.PutUint32(main[20:], 0)
	le.PutUint32(main[28:], slices.Max(largest))
	if !bytes.Equal(actual.Main, main) || !equalMetadata(actual.Metadata, want.Metadata) || len(actual.Streams) != len(want.Streams) {
		return fmt.Errorf("output main header or file metadata differs")
	}
	for id, stream := range actual.Streams {
		original := want.Streams[id]
		header := bytes.Clone(original.Header)
		le.PutUint32(header[32:], uint32(p.lengths[id]))
		le.PutUint32(header[36:], largest[id])
		if stream.Kind != original.Kind || stream.Handler != original.Handler || stream.Scale != original.Scale || stream.Rate != original.Rate ||
			!bytes.Equal(stream.Header, header) || !bytes.Equal(stream.Format, original.Format) || !equalMetadata(stream.Metadata, original.Metadata) {
			return fmt.Errorf("output stream %02d configuration or metadata differs", id)
		}
	}
	return nil
}

func equalMetadata(a, b []avi.MetadataChunk) bool {
	return slices.EqualFunc(a, b, func(x, y avi.MetadataChunk) bool {
		return x.ID == y.ID && bytes.Equal(x.Data, y.Data)
	})
}

func (a *Source) checkUnchanged() error {
	info, err := a.f.Stat()
	if err != nil {
		return err
	}
	if info.Size() != a.info.Size() || !info.ModTime().Equal(a.info.ModTime()) {
		return fmt.Errorf("source changed during output")
	}
	return nil
}

// CheckDestination rejects source aliases and unsafe or conflicting destinations.
func (a *Source) CheckDestination(destination string, overwrite bool) error {
	info, err := os.Lstat(destination)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("destination is not a regular file: %s", destination)
	}
	if os.SameFile(info, a.info) {
		return fmt.Errorf("destination aliases source: %s", destination)
	}
	if !overwrite {
		return fmt.Errorf("destination already exists: %s", destination)
	}
	return nil
}

// Export publishes only a verified output; existing files remain until replacement.
func (p *OutputPlan) Export(ctx context.Context, destination string, overwrite bool) (err error) {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := p.source.checkUnchanged(); err != nil {
		return err
	}
	if err := p.source.CheckDestination(destination, overwrite); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(destination), ".dvsplit-*.tmp")
	if err != nil {
		return fmt.Errorf("create temporary output: %w", err)
	}
	name := f.Name()
	defer func() {
		if f != nil {
			if closeErr := f.Close(); err == nil && closeErr != nil {
				err = closeErr
			}
		}
		if removeErr := os.Remove(name); removeErr != nil && !os.IsNotExist(removeErr) {
			err = errors.Join(err, fmt.Errorf("remove temporary output: %w", removeErr))
		}
	}()
	digests, size, err := p.write(ctx, f)
	if err != nil {
		return err
	}
	if err := f.Sync(); err != nil {
		return fmt.Errorf("flush output: %w", err)
	}
	if err := f.Close(); err != nil {
		return err
	}
	f, err = os.Open(name)
	if err != nil {
		return err
	}
	if err := p.verify(ctx, f, digests, size); err != nil {
		return err
	}
	if err := p.source.checkUnchanged(); err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	f = nil
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := p.source.CheckDestination(destination, overwrite); err != nil {
		return err
	}
	if overwrite {
		if err := os.Rename(name, destination); err != nil {
			return fmt.Errorf("replace verified output: %w", err)
		}
	} else if err := os.Link(name, destination); err != nil {
		return fmt.Errorf("publish output without overwrite: %w", err)
	}
	return nil
}
