package media

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"sort"

	"github.com/archeopternix/gompeg/mp2"
	"github.com/archeopternix/gompeg/mpeg2"
	"github.com/archeopternix/gompeg/mpegts"
	"github.com/k-danil/go-astits/v3/demux"
	"github.com/k-danil/go-astits/v3/pes"
	"github.com/k-danil/go-astits/v3/psi"
	"github.com/k-danil/go-astits/v3/ts"
)

// TransportInfo describes the detected program without assigning DV-only fields.
type TransportInfo struct {
	PacketSize      int               `json:"packet_size"`
	ProgramNumber   uint16            `json:"program_number"`
	PCRPID          uint16            `json:"pcr_pid"`
	VideoPID        uint16            `json:"video_pid"`
	Streams         []TransportStream `json:"streams"`
	AUXRecognized   bool              `json:"aux_recognized"`
	MetadataMapping string            `json:"metadata_mapping"`
}

// TransportStream reports a declared elementary or private PES stream.
type TransportStream struct {
	PID   uint16 `json:"pid"`
	Type  uint8  `json:"stream_type"`
	Codec string `json:"codec"`
}

// CutInfo records the difference between a recording boundary and an export cut.
type CutInfo struct {
	Policy          string           `json:"policy"`
	DetectedStart   int64            `json:"detected_start_frame"`
	DetectedEnd     int64            `json:"detected_end_frame"`
	Adjustment      int64            `json:"adjustment_frames"`
	Independent     bool             `json:"independent"`
	AudioAdjustment map[uint16]int64 `json:"audio_adjustment_90k,omitempty"`
	MetadataMapping string           `json:"metadata_mapping,omitempty"`
}

// Bound retained metadata independently of input length. Payloads are never indexed.
const maxTransportEntries = 1 << 20

type transportPES struct {
	first, last, es, size int64
	pts, dts              *int64
	streamID              uint8
	digest                [32]byte
	aux                   []byte
	aligned               bool
}

type transportGOP struct {
	frame, frames, first, end int64
	pes                       int
	safe, complete            bool
}

type transportClock struct{ offset, value int64 }

type transportSource struct {
	program    mpegts.Program
	video      uint16
	pes        map[uint16][]transportPES
	audioRates map[uint16]int
	gops       []transportGOP
	clocks     []transportClock
	tables     []byte
	frames     int64
}

func readTransport(ctx context.Context, f *os.File, packetSize int, options ReadOptions) (*Source, error) {
	if packetSize != ts.PacketSize {
		return nil, fmt.Errorf("%d-byte MPEG-TS detected; HDV splitting currently requires 188-byte packets", packetSize)
	}
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if info.Size()%188 != 0 {
		return nil, fmt.Errorf("truncated MPEG-TS packet: %w", io.ErrUnexpectedEOF)
	}
	t := &transportSource{pes: make(map[uint16][]transportPES), audioRates: make(map[uint16]int)}
	a := &Source{ctx: ctx, f: f, info: info, retain: options.RetainPackets, transport: t}
	a.summary = Summary{Source: f.Name(), YearStart: options.YearStart, AudioStreams: []int{}, Warnings: []string{}}
	r, err := mpegts.NewReader(ctx, io.NewSectionReader(f, 0, info.Size()))
	if err != nil {
		return nil, err
	}
	defer r.Close()
	entries := 0
	for {
		p, err := r.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		switch p.Kind {
		case mpegts.ProgramEvent:
			if len(t.program.Streams) > 0 && !sameProgram(t.program, *p.Program) {
				return nil, fmt.Errorf("HDV program configuration changes are unsupported")
			}
			t.program = *p.Program
		case mpegts.ClockEvent:
			t.clocks = append(t.clocks, transportClock{p.FirstOffset, *p.PCR27MHz})
			entries++
		case mpegts.PESEvent:
			var header pes.Data
			if err := header.ParseTruncated(p.Header); err != nil {
				return nil, fmt.Errorf("HDV PES header: %w", err)
			}
			if h := header.Header.OptionalHeader; h != nil && (h.HasCRC || h.ScramblingControl != 0) {
				return nil, fmt.Errorf("HDV PES CRC chaining or scrambling on PID 0x%x is unsupported for scene export", p.PID)
			}
			refs := t.pes[p.PID]
			es := int64(0)
			if len(refs) > 0 {
				prev := refs[len(refs)-1]
				es = prev.es + prev.size
			}
			ref := transportPES{first: p.FirstOffset, last: p.LastOffset, es: es, size: int64(len(p.Data)), pts: p.PTS90k, dts: p.DTS90k, streamID: p.StreamID, digest: sha256.Sum256(p.Data)}
			for _, s := range t.program.Streams {
				if s.PID == p.PID && s.StreamType == 0xa1 && p.StreamID == 0xbf {
					ref.aux = sonyAUX(p.Data)
				}
			}
			t.pes[p.PID] = append(refs, ref)
			entries++
		}
		if entries > maxTransportEntries {
			return nil, fmt.Errorf("HDV PES/clock index exceeds %d entries", maxTransportEntries)
		}
	}
	if len(t.program.Streams) == 0 || len(t.clocks) == 0 {
		return nil, fmt.Errorf("HDV requires a complete single program and PCR")
	}
	if t.program.PCRPID < 0x20 || t.program.PCRPID >= ts.PIDNull || t.program.PCRPID == t.program.PMTPID {
		return nil, fmt.Errorf("HDV has an unsupported PCR PID 0x%x", t.program.PCRPID)
	}
	for i := 1; i < len(t.clocks); i++ {
		if t.clocks[i].value-t.clocks[i-1].value > 2700000 {
			return nil, fmt.Errorf("HDV PCR spacing exceeds 100 ms at offset %d", t.clocks[i].offset)
		}
	}
	ti := &TransportInfo{PacketSize: 188, ProgramNumber: t.program.Number, PCRPID: t.program.PCRPID, MetadataMapping: "unavailable"}
	videoFound := false
	for _, s := range t.program.Streams {
		codec := "private PES"
		switch s.StreamType {
		case 2:
			if videoFound {
				return nil, fmt.Errorf("HDV requires exactly one MPEG-2 video stream")
			}
			videoFound = true
			t.video = s.PID
			ti.VideoPID = s.PID
			codec = "mpeg2video"
		case 3:
			a.summary.AudioStreams = append(a.summary.AudioStreams, int(s.PID))
			codec = "mp2"
		default:
			kind := psi.StreamType(s.StreamType)
			if kind.IsAudio() || kind.IsVideo() {
				return nil, fmt.Errorf("unsupported HDV media codec %s on PID 0x%x", kind, s.PID)
			}
			if s.StreamType != 6 && s.StreamType < 0x80 {
				return nil, fmt.Errorf("unsupported HDV stream type 0x%x on PID 0x%x", s.StreamType, s.PID)
			}
		}
		if len(t.pes[s.PID]) == 0 {
			return nil, fmt.Errorf("HDV PID 0x%x has no complete PES payload", s.PID)
		}
		if s.StreamType == 3 {
			var previous *int64
			for _, p := range t.pes[s.PID] {
				if p.pts != nil {
					if previous != nil && *p.pts <= *previous {
						return nil, fmt.Errorf("audio PID 0x%x has non-increasing PES timestamps", s.PID)
					}
					previous = p.pts
				}
			}
		}
		ti.Streams = append(ti.Streams, TransportStream{s.PID, s.StreamType, codec})
	}
	if !videoFound {
		return nil, fmt.Errorf("MPEG-TS contains no supported MPEG-2 video stream")
	}
	a.summary.VideoStream = int(t.video)
	a.summary.Transport = ti
	if err := a.readTransportVideo(options); err != nil {
		return nil, err
	}
	for _, pid := range a.summary.AudioStreams {
		if err := a.readTransportAudio(uint16(pid)); err != nil {
			return nil, err
		}
	}
	if err := a.readTransportTables(); err != nil {
		return nil, err
	}
	if err := a.validateTransportPackets(); err != nil {
		return nil, err
	}
	return a, nil
}

func (a *Source) validateTransportPackets() error {
	t := a.transport
	allowed := map[uint16]bool{0: true, t.program.PMTPID: true, t.program.PCRPID: true, ts.PIDNull: true}
	for _, s := range t.program.Streams {
		allowed[s.PID] = true
	}
	pb, err := ts.NewPacketBuffer(a.ctx, io.NewSectionReader(a.f, 0, a.info.Size()), ts.PacketBufferConfig{PacketSize: 188})
	if err != nil {
		return err
	}
	p := ts.NewPacket()
	defer p.Close()
	seen := map[uint16]bool{}
	for {
		err := pb.Next(p)
		if errors.Is(err, ts.ErrNoMorePackets) {
			return nil
		}
		if err != nil {
			return err
		}
		pid := p.Header.PID
		if !allowed[pid] {
			return fmt.Errorf("HDV contains undeclared PID 0x%x; refusing to omit it", pid)
		}
		if pid == t.program.PCRPID && len(t.pes[pid]) == 0 && p.Header.HasPayload {
			return fmt.Errorf("undeclared PCR PID 0x%x carries payload; refusing to omit or guess its meaning", pid)
		}
		if _, media := t.pes[pid]; media && p.Header.HasPayload && !seen[pid] {
			if !p.Header.PayloadUnitStartIndicator {
				return fmt.Errorf("HDV PID 0x%x begins inside a PES", pid)
			}
			seen[pid] = true
		}
	}
}

// Program/ES descriptors must survive unchanged, including unknown private tags.
func sameProgram(a, b mpegts.Program) bool {
	if a.TransportStreamID != b.TransportStreamID || a.Number != b.Number || a.PMTPID != b.PMTPID || a.PCRPID != b.PCRPID || !bytes.Equal(a.Descriptors, b.Descriptors) || len(a.Streams) != len(b.Streams) {
		return false
	}
	for i, s := range a.Streams {
		v := b.Streams[i]
		if s.PID != v.PID || s.StreamType != v.StreamType || !bytes.Equal(s.Descriptors, v.Descriptors) {
			return false
		}
	}
	return true
}

func (a *Source) readTransportVideo(options ReadOptions) error {
	t := a.transport
	es, err := mpegts.NewElementaryReader(a.ctx, io.NewSectionReader(a.f, 0, a.info.Size()), t.video)
	if err != nil {
		return err
	}
	defer es.Close()
	r := mpeg2.NewGOPReader(es)
	refs := t.pes[t.video]
	var sequence mpeg2.Sequence
	for {
		g, err := r.NextGOP()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		if !g.Sequence.HasExtension {
			return fmt.Errorf("HDV MPEG-2 sequence configuration is incomplete")
		}
		if len(t.gops) == 0 {
			sequence = g.Sequence
		} else if g.Sequence.Width != sequence.Width || g.Sequence.Height != sequence.Height || g.Sequence.FrameRate != sequence.FrameRate {
			return fmt.Errorf("HDV video dimensions or frame rate change")
		}
		frames := int64(0)
		for i, p := range g.Pictures {
			if p.Coding.RepeatFirstField {
				return fmt.Errorf("HDV repeated-field timing is not supported for scene planning")
			}
			if p.Coding.Structure != mpeg2.FramePicture {
				if p.PairIndex < 0 {
					return fmt.Errorf("HDV has an unpaired video field")
				}
				if p.PairIndex < i {
					continue
				}
			}
			frames++
		}
		index := sort.Search(len(refs), func(i int) bool { return refs[i].es >= g.Offset })
		aligned := index < len(refs) && refs[index].es == g.Offset
		if index == len(refs) || !aligned {
			index = sort.Search(len(refs), func(i int) bool { return refs[i].es > g.Offset }) - 1
		}
		if index < 0 {
			return fmt.Errorf("HDV GOP cannot be mapped to source PES")
		}
		t.gops = append(t.gops, transportGOP{t.frames, frames, refs[index].first, g.Offset + g.Size, index, g.Safety == mpeg2.CutSafe && aligned, g.Complete})
		t.frames += frames
		if len(t.gops) > maxTransportEntries {
			return fmt.Errorf("HDV GOP index capacity exceeded")
		}
	}
	if t.frames == 0 {
		return fmt.Errorf("HDV contains no complete video frames")
	}
	p := Profile{System: "HDV", Width: uint32(sequence.Width), Height: uint32(sequence.Height), Rate: uint32(sequence.FrameRate.Num), Scale: uint32(sequence.FrameRate.Den)}
	if p.Scale == 0 || p.Rate == 0 {
		return fmt.Errorf("HDV frame rate is unknown")
	}
	fps := nominalFPS(p)
	if (fps != 24 && fps != 25 && fps != 30 && fps != 50 && fps != 60) ||
		(uint64(p.Rate) != uint64(fps)*uint64(p.Scale) && uint64(p.Rate)*1001 != uint64(fps)*1000*uint64(p.Scale)) {
		return fmt.Errorf("unsupported HDV frame rate %d/%d", p.Rate, p.Scale)
	}
	var anchorFrame, anchorPTS int64
	haveAnchor := false
	for _, g := range t.gops {
		pts := refs[g.pes].pts
		if !g.safe || pts == nil {
			continue
		}
		if haveAnchor {
			expected := (g.frame - anchorFrame) * 90000 * int64(p.Scale) / int64(p.Rate)
			if delta := *pts - anchorPTS; delta < expected-1 || delta > expected+1 {
				return fmt.Errorf("HDV video timestamps disagree with frame timing at frame %d", g.frame)
			}
		}
		anchorFrame, anchorPTS, haveAnchor = g.frame, *pts, true
	}
	a.summary.Profile = p
	a.summary.Format = Format{Container: "MPEG-TS", Codec: "mpeg2video", System: p.System, Width: p.Width, Height: p.Height, FPSNum: p.Rate, FPSDen: p.Scale, Frames: t.frames}
	var aux []transportPES
	for _, refs := range t.pes {
		for _, ref := range refs {
			if ref.aux != nil {
				aux = append(aux, ref)
			}
		}
	}
	sort.Slice(aux, func(i, j int) bool { return aux[i].first < aux[j].first })
	a.summary.Transport.AUXRecognized = len(aux) > 0
	if len(aux) > 0 {
		a.summary.Transport.MetadataMapping = "GOP packet order"
		a.summary.Warnings = append(a.summary.Warnings, "Sony AUX metadata is associated by packet order at GOP precision; tape timecode is reported but not used for frame-accurate detection")
	}
	for i, g := range t.gops {
		meta := Metadata{}
		idx := sort.Search(len(aux), func(j int) bool { return aux[j].first >= g.first })
		limit := a.info.Size()
		if i+1 < len(t.gops) {
			limit = t.gops[i+1].first
		}
		if idx < len(aux) && aux[idx].first < limit {
			meta = parseSonyAUX(aux[idx].aux, p, options.YearStart)
		}
		for frame := int64(0); frame < g.frames; frame++ {
			observed := Metadata{}
			if frame == 0 {
				observed = meta
			}
			a.summary.Metadata.add(observed, g.frame+frame)
			// Packet order does not establish an exact SMPTE-to-frame association.
			observed[TimecodeField] = Field{}
			if options.VisitFrame != nil {
				if err := options.VisitFrame(Frame{int(t.video), g.frame + frame, g.first, p, observed}); err != nil {
					return err
				}
			}
		}
	}
	if len(aux) == 0 {
		a.summary.Warnings = append(a.summary.Warnings, "no recognized Sony HDV AUX recording metadata; camera boundaries cannot be inferred from GOP timecode")
	}
	return nil
}

func (a *Source) readTransportAudio(pid uint16) error {
	es, err := mpegts.NewElementaryReader(a.ctx, io.NewSectionReader(a.f, 0, a.info.Size()), pid)
	if err != nil {
		return err
	}
	defer es.Close()
	r := mp2.NewReader(es)
	refs := a.transport.pes[pid]
	idx := 0
	channels := 0
	for {
		f, err := r.NextFrame()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		if channels == 0 {
			channels = f.Header.Channels
			a.transport.audioRates[pid] = f.Header.SampleRate
		}
		if channels != f.Header.Channels || a.transport.audioRates[pid] != f.Header.SampleRate {
			return fmt.Errorf("audio PID 0x%x changes format", pid)
		}
		for idx < len(refs) && refs[idx].es <= f.Offset {
			refs[idx].aligned = refs[idx].es == f.Offset
			idx++
		}
	}
	if channels == 0 {
		return fmt.Errorf("audio PID 0x%x contains no complete MP2 frames", pid)
	}
	return nil
}

func (a *Source) readTransportTables() error {
	t := a.transport
	d := demux.New(a.ctx, io.NewSectionReader(a.f, 0, a.info.Size()), demux.WithPacketSize(188))
	defer d.Close()
	seen := map[uint16]bool{}
	for len(seen) < 2 {
		ev, err := d.Next()
		if err != nil {
			return fmt.Errorf("HDV program tables: %w", err)
		}
		if ev != demux.EventPAT && ev != demux.EventPMT {
			if ev == demux.EventPES {
				d.PES().Close()
			}
			continue
		}
		pid, _ := d.Section()
		if pid != 0 && pid != t.program.PMTPID || seen[pid] {
			continue
		}
		span := d.SectionSpan()
		pb, err := ts.NewPacketBuffer(a.ctx, io.NewSectionReader(a.f, span.FirstPacketOffset, span.LastPacketOffset-span.FirstPacketOffset+188), ts.PacketBufferConfig{PacketSize: 188})
		if err != nil {
			return err
		}
		p := ts.NewPacket()
		for {
			err := pb.Next(p)
			if errors.Is(err, ts.ErrNoMorePackets) {
				break
			}
			if err != nil {
				p.Close()
				return err
			}
			if p.Header.PID == pid {
				t.tables = append(t.tables, p.Raw()...)
			}
		}
		p.Close()
		seen[pid] = true
		if len(t.tables) > 128<<10 {
			return fmt.Errorf("HDV table snapshot exceeds budget")
		}
	}
	return nil
}

// Sony-specific shape in a declared A1/private_stream_2 PES, never arbitrary TS
// bytes. Layout reference: https://github.com/xingrz/hdvmerge/blob/master/docs/hdv-internals.md
func sonyAUX(data []byte) []byte {
	var match []byte
	for i := 0; i+14 <= len(data); i++ {
		p := data[i : i+14]
		if p[0] == 0x63 && p[5] == 0xc0 && p[10] == 0xff {
			if match != nil && !bytes.Equal(p, match) {
				return nil
			}
			match = p
		}
	}
	return bytes.Clone(match)
}

func parseSonyAUX(p []byte, profile Profile, year int) Metadata {
	var m Metadata
	m.pack([]byte{0x62, 0, p[7], p[8], p[9]}, profile, year)
	m.pack([]byte{0x63, 0xff, p[11], p[12], p[13]}, profile, year)
	// Drop-frame flag semantics are not established by this camera-specific layout.
	if p[2]&0x40 == 0 {
		m.pack([]byte{0x13, p[2], p[3], p[4], p[1]}, profile, year)
	}
	return m
}
