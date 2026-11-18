package media

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"hash"
	"io"
	"os"
	"sort"

	"github.com/archeopternix/gompeg/mp2"
	"github.com/archeopternix/gompeg/mpegts"
	"github.com/k-danil/go-astits/v3/mux"
	"github.com/k-danil/go-astits/v3/ts"
)

type transportSelection struct {
	begin, end int
	low, high  int64
}

type transportPlan struct {
	streams     map[uint16]transportSelection
	first, last int64
	clock       int64
}

// AlignFrame selects the first independently copyable, PES-aligned GOP at or
// after a proposed boundary. Source endpoints are never trimmed to make a cut.
func (a *Source) AlignFrame(frame int64, policy string) (int64, error) {
	if a.transport == nil {
		if policy != "" {
			return 0, fmt.Errorf("--cut applies only to HDV MPEG-TS input")
		}
		return frame, nil
	}
	if policy == "" {
		policy = "gop"
	}
	if policy != "gop" && policy != "strict" {
		return 0, fmt.Errorf("invalid HDV cut policy %q", policy)
	}
	t := a.transport
	if frame < 0 || frame > t.frames {
		return 0, fmt.Errorf("invalid HDV frame boundary")
	}
	if frame == t.frames {
		g := t.gops[len(t.gops)-1]
		refs := t.pes[t.video]
		last := refs[len(refs)-1]
		if !g.complete || g.end != last.es+last.size {
			return 0, fmt.Errorf("HDV final GOP boundary is unverified; refusing to drop or repair the source tail")
		}
		return frame, nil
	}
	for _, g := range t.gops {
		if g.frame < frame || !g.safe || t.pes[t.video][g.pes].pts == nil {
			continue
		}
		if (frame == 0 || policy == "strict") && g.frame != frame {
			break
		}
		return g.frame, nil
	}
	if frame > 0 && policy == "gop" {
		return a.AlignFrame(t.frames, "strict")
	}
	return 0, fmt.Errorf("no independent PES-aligned HDV GOP at %s frame %d", policy, frame)
}

func (a *Source) planTransport(start, end int64) (*OutputPlan, error) {
	if start < 0 || end <= start || end > a.transport.frames {
		return nil, fmt.Errorf("invalid HDV frame interval [%d,%d)", start, end)
	}
	for _, frame := range []int64{start, end} {
		if _, err := a.AlignFrame(frame, "strict"); err != nil {
			return nil, err
		}
	}
	t := a.transport
	begin := sort.Search(len(t.gops), func(i int) bool { return t.gops[i].frame >= start })
	finish := sort.Search(len(t.gops), func(i int) bool { return t.gops[i].frame >= end })
	vbegin, vend := t.gops[begin].pes, len(t.pes[t.video])
	if finish < len(t.gops) {
		vend = t.gops[finish].pes
	}
	cut := &CutInfo{Independent: true, AudioAdjustment: map[uint16]int64{}, MetadataMapping: a.summary.Transport.MetadataMapping}
	tp := &transportPlan{streams: make(map[uint16]transportSelection), first: a.info.Size()}
	videoPTS := t.pes[t.video][vbegin].pts
	if videoPTS == nil {
		return nil, fmt.Errorf("HDV output must start at a video PES with PTS")
	}
	for _, s := range t.program.Streams {
		refs := t.pes[s.PID]
		first, last := 0, len(refs)
		if s.PID == t.video {
			first, last = vbegin, vend
		} else if s.StreamType == 3 {
			var err error
			first, err = a.audioCut(s.PID, start)
			if err != nil {
				return nil, err
			}
			last, err = a.audioCut(s.PID, end)
			if err != nil {
				return nil, err
			}
			if first >= last {
				return nil, fmt.Errorf("HDV scene contains no complete audio PES on PID 0x%x", s.PID)
			}
			if refs[first].pts == nil {
				return nil, fmt.Errorf("first audio PES on PID 0x%x has no PTS", s.PID)
			}
			cut.AudioAdjustment[s.PID] = *refs[first].pts - *videoPTS
		} else {
			if start > 0 {
				first = sort.Search(len(refs), func(i int) bool { return refs[i].first >= t.gops[begin].first })
			}
			if finish < len(t.gops) {
				last = sort.Search(len(refs), func(i int) bool { return refs[i].first >= t.gops[finish].first })
			}
		}
		selection := transportSelection{begin: first, end: last}
		if first < last {
			selection.low, selection.high = refs[first].first, a.info.Size()
			if last < len(refs) {
				selection.high = refs[last].first
			}
			tp.first = min(tp.first, selection.low)
			tp.last = max(tp.last, refs[last-1].last+188)
		}
		tp.streams[s.PID] = selection
	}
	if end == t.frames {
		tp.last = a.info.Size()
	}
	ci := sort.Search(len(t.clocks), func(i int) bool { return t.clocks[i].offset > tp.first }) - 1
	if ci < 0 {
		ci = 0
	}
	tp.clock = t.clocks[ci].value
	return &OutputPlan{source: a, transport: tp, Cut: cut}, nil
}

func (a *Source) audioCut(pid uint16, frame int64) (int, error) {
	t := a.transport
	refs := t.pes[pid]
	if frame == 0 {
		if !refs[0].aligned {
			return 0, fmt.Errorf("audio PID 0x%x begins inside an MP2 frame", pid)
		}
		return 0, nil
	}
	if frame == t.frames {
		return len(refs), nil
	}
	i := sort.Search(len(t.gops), func(i int) bool { return t.gops[i].frame >= frame })
	pts := t.pes[t.video][t.gops[i].pes].pts
	if pts == nil {
		return 0, fmt.Errorf("HDV GOP lacks a timestamp for audio alignment")
	}
	best := -1
	distance := int64(mp2.SamplesPerFrame*90000/int64(t.audioRates[pid])) + 1
	for i, p := range refs {
		if !p.aligned || p.pts == nil {
			continue
		}
		d := *p.pts - *pts
		if d < 0 {
			d = -d
		}
		if d < distance {
			distance = d
			best = i
		}
	}
	if best < 0 {
		return 0, fmt.Errorf("no complete audio PES within one MP2 frame of HDV cut on PID 0x%x", pid)
	}
	return best, nil
}

type transportOutput struct {
	dst    io.Writer
	digest hash.Hash
	size   int64
}

func (w *transportOutput) Write(b []byte) (int, error) {
	n, err := w.dst.Write(b)
	if n > 0 {
		_, _ = w.digest.Write(b[:n])
		w.size += int64(n)
	}
	if err == nil && n != len(b) {
		err = io.ErrShortWrite
	}
	return n, err
}

// Copy original packets in transport order. Only continuity counters change;
// original PSI/program descriptors, PES payloads, clocks and private data survive.
func (p *OutputPlan) writeTransport(ctx context.Context, f *os.File) ([][]byte, int64, error) {
	t, tp := p.source.transport, p.transport
	buffer := bufio.NewWriterSize(f, 256<<10)
	out := &transportOutput{dst: buffer, digest: sha256.New()}
	m := mux.New(ctx, out)
	last := map[uint16]uint8{}
	seen := map[uint16]bool{}
	emit := func(packet *ts.Packet) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		pid := packet.Header.PID
		if packet.Header.HasPayload && seen[pid] {
			last[pid] = (last[pid] + 1) & 15
		}
		packet.Header.ContinuityCounter = last[pid]
		if packet.Header.HasPayload {
			seen[pid] = true
		}
		packet.UpdateHeader()
		_, err := m.WritePacket(packet)
		return err
	}
	packet := ts.NewPacket()
	defer packet.Close()
	for offset := 0; offset < len(t.tables); offset += 188 {
		if _, err := packet.ParseAt(bytes.Clone(t.tables[offset:offset+188]), int64(offset), nil, nil); err != nil {
			return nil, 0, err
		}
		if err := emit(packet); err != nil {
			return nil, 0, err
		}
	}
	clock := ts.Packet{Header: ts.PacketHeader{PID: t.program.PCRPID, HasAdaptationField: true}, AdaptationField: ts.PacketAdaptationField{HasPCR: true, PCR: ts.ClockReference((tp.clock%((1<<33)*300) + ((1 << 33) * 300)) % ((1 << 33) * 300)), StuffingLength: 176}}
	if err := emit(&clock); err != nil {
		return nil, 0, err
	}
	pb, err := ts.NewPacketBuffer(ctx, io.NewSectionReader(p.source.f, tp.first, tp.last-tp.first), ts.PacketBufferConfig{PacketSize: 188})
	if err != nil {
		return nil, 0, err
	}
	for {
		err := pb.Next(packet)
		if errors.Is(err, ts.ErrNoMorePackets) {
			break
		}
		if err != nil {
			return nil, 0, err
		}
		offset := packet.Offset + tp.first
		pid := packet.Header.PID
		selection, media := tp.streams[pid]
		keep := media && selection.begin < selection.end && offset >= selection.low && offset < selection.high
		if pid == 0 || pid == t.program.PMTPID || pid == ts.PIDNull {
			keep = true
		}
		if pid == t.program.PCRPID && !packet.Header.HasPayload {
			keep = true
		}
		if keep {
			if err := emit(packet); err != nil {
				return nil, 0, err
			}
		} else if pid == t.program.PCRPID && packet.Header.HasAdaptationField && packet.AdaptationField.HasPCR {
			// A clock on an excluded PES is retained without copying that PES's data.
			clock.AdaptationField.PCR = packet.AdaptationField.PCR
			if err := emit(&clock); err != nil {
				return nil, 0, err
			}
		}
	}
	if err := buffer.Flush(); err != nil {
		return nil, 0, err
	}
	return [][]byte{out.digest.Sum(nil)}, out.size, nil
}

func (p *OutputPlan) verifyTransport(ctx context.Context, f *os.File, digests [][]byte, size int64) error {
	info, err := f.Stat()
	if err != nil {
		return err
	}
	if info.Size() != size {
		return fmt.Errorf("HDV output size differs")
	}
	t := p.source.transport
	r, err := mpegts.NewReader(ctx, io.NewSectionReader(f, 0, size))
	if err != nil {
		return err
	}
	defer r.Close()
	counts := map[uint16]int{}
	haveProgram, haveClock := false, false
	for {
		packet, err := r.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return fmt.Errorf("HDV output readback: %w", err)
		}
		switch packet.Kind {
		case mpegts.ProgramEvent:
			if !sameProgram(t.program, *packet.Program) {
				return fmt.Errorf("HDV output program/descriptors differ")
			}
			haveProgram = true
		case mpegts.ClockEvent:
			haveClock = true
		case mpegts.PESEvent:
			selection, ok := p.transport.streams[packet.PID]
			i := selection.begin + counts[packet.PID]
			if !ok || i >= selection.end {
				return fmt.Errorf("unexpected HDV output PES on PID 0x%x", packet.PID)
			}
			want := t.pes[packet.PID][i]
			if int64(len(packet.Data)) != want.size || sha256.Sum256(packet.Data) != want.digest || packet.StreamID != want.streamID || !sameTimestamp(packet.PTS90k, want.pts) || !sameTimestamp(packet.DTS90k, want.dts) {
				return fmt.Errorf("HDV PID 0x%x PES payload/order/timestamp differs", packet.PID)
			}
			counts[packet.PID]++
		}
	}
	if !haveProgram || !haveClock {
		return fmt.Errorf("HDV output has no program or PCR")
	}
	for pid, selection := range p.transport.streams {
		if counts[pid] != selection.end-selection.begin {
			return fmt.Errorf("HDV output PES count differs on PID 0x%x", pid)
		}
	}
	h := sha256.New()
	reader := io.NewSectionReader(f, 0, size)
	buffer := make([]byte, 256<<10)
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		n, err := reader.Read(buffer)
		if n > 0 {
			_, _ = h.Write(buffer[:n])
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
	}
	if !bytes.Equal(h.Sum(nil), digests[0]) {
		return fmt.Errorf("HDV transport SHA-256 differs")
	}
	return nil
}

func sameTimestamp(a, b *int64) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return (*a-*b)%(1<<33) == 0
}
