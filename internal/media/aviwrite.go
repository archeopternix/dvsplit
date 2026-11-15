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
	"math/bits"
	"os"
	"path/filepath"
	"sort"
)

type aviPacket struct {
	stream                 int
	offset, size, position int64 // Position is a video frame number or audio byte position.
}

type pcmFormat struct {
	rate, align uint32
	rounding    int // -1 floors, 0 rounds to nearest (ties up), 1 ceilings.
}

type aviSegment struct {
	first, end   int
	offset, size int64
	mediaBytes   int64
	counts       []int
	durations    []uint32
}

// OutputPlan retains validated packet references for one lossless export.
// Its source must remain open until Export completes.
type OutputPlan struct {
	source                  *Source
	packets                 []aviPacket
	pcm                     []pcmFormat
	lengths, largest        []uint32
	segments                []aviSegment
	headerSize, size, limit int64
	indexCapacity           int
	openDML                 bool
}

func audioBoundary(frame int64, rate uint32, profile Profile, rounding int) (int64, error) {
	if frame < 0 || profile.Rate == 0 || profile.Scale == 0 {
		return 0, fmt.Errorf("invalid audio boundary timing")
	}
	hi, lo := bits.Mul64(uint64(frame), uint64(profile.Scale))
	if hi != 0 {
		return 0, fmt.Errorf("audio boundary overflow")
	}
	hi, lo = bits.Mul64(lo, uint64(rate))
	denominator := uint64(profile.Rate)
	if hi >= denominator {
		return 0, fmt.Errorf("audio boundary overflow")
	}
	quotient, remainder := bits.Div64(hi, lo, denominator)
	if (rounding == 0 && remainder*2 >= denominator) || (rounding > 0 && remainder != 0) {
		if quotient == math.MaxUint64 {
			return 0, fmt.Errorf("audio boundary overflow")
		}
		quotient++
	}
	if quotient > math.MaxInt64 {
		return 0, fmt.Errorf("audio boundary overflow")
	}
	return int64(quotient), nil
}

// A source may itself be an interval whose sample count differs from nearest
// rounding. Choose one rule for all its boundaries, preserving both endpoints.
func audioRounding(samples, frames int64, rate uint32, profile Profile) (int, error) {
	nearest, err := audioBoundary(frames, rate, profile, 0)
	if err != nil {
		return 0, err
	}
	if samples == nearest {
		return 0, nil
	}
	for _, rounding := range []int{-1, 1} {
		boundary, err := audioBoundary(frames, rate, profile, rounding)
		if err != nil {
			return 0, err
		}
		if samples == boundary {
			return rounding, nil
		}
	}
	return 0, fmt.Errorf("sample count differs from video duration by at least one sample")
}

func (a *Source) writerAudioFormats() ([]pcmFormat, error) {
	if !a.retain || len(a.packetRefs) == 0 {
		return nil, fmt.Errorf("writer requires retained packet references")
	}
	if u32(a.main[20:]) != 0 {
		return nil, fmt.Errorf("AVI preroll is unsupported for output")
	}
	formats := make([]pcmFormat, len(a.streams))
	for id, s := range a.streams {
		if u32(s.header[16:]) != 0 || u32(s.header[28:]) != 0 {
			return nil, fmt.Errorf("stream %02d: nonzero start or preroll is unsupported for output", id)
		}
		if s.kind != "auds" {
			if u32(s.header[44:]) != 0 {
				return nil, fmt.Errorf("DV stream %02d: fixed sample size is unsupported", id)
			}
			continue
		}
		b, err := a.prefix(s.formatChunk, 16)
		if err != nil {
			return nil, err
		}
		tag := binary.LittleEndian.Uint16(b)
		channels := uint32(binary.LittleEndian.Uint16(b[2:]))
		rate, byteRate := u32(b[4:]), u32(b[8:])
		align, width := uint32(binary.LittleEndian.Uint16(b[12:])), uint32(binary.LittleEndian.Uint16(b[14:]))
		if tag != 1 && tag != 0xfffe {
			return nil, fmt.Errorf("audio stream %02d: PCM required, got format %#x", id, tag)
		}
		if s.formatChunk.size != 16 {
			b, err = a.prefix(s.formatChunk, 18)
			if err != nil {
				return nil, err
			}
			if int64(binary.LittleEndian.Uint16(b[16:]))+18 > s.formatChunk.size {
				return nil, fmt.Errorf("audio stream %02d: truncated format extension", id)
			}
		}
		if tag == 0xfffe {
			b, err = a.prefix(s.formatChunk, 40)
			if err != nil {
				return nil, err
			}
			pcmGUID := []byte{1, 0, 0, 0, 0, 0, 0x10, 0, 0x80, 0, 0, 0xaa, 0, 0x38, 0x9b, 0x71}
			validBits, mask := uint32(binary.LittleEndian.Uint16(b[18:])), u32(b[20:])
			if binary.LittleEndian.Uint16(b[16:]) < 22 || !bytes.Equal(b[24:40], pcmGUID) || validBits == 0 || validBits > width ||
				(mask != 0 && (uint32(bits.OnesCount32(mask)) != channels || mask&^uint32(0x3ffff) != 0)) {
				return nil, fmt.Errorf("audio stream %02d: invalid or unsupported extensible PCM format", id)
			}
		}
		if channels == 0 || rate == 0 || width == 0 || width%8 != 0 || align == 0 || align != channels*(width/8) ||
			uint64(byteRate) != uint64(rate)*uint64(align) || uint64(s.rate) != uint64(s.scale)*uint64(rate) || u32(s.header[44:]) != align {
			return nil, fmt.Errorf("audio stream %02d: inconsistent PCM format or stream timing", id)
		}
		if s.bytes%int64(align) != 0 || s.bytes/int64(align) != int64(s.length) {
			return nil, fmt.Errorf("audio stream %02d: sample count does not establish video alignment", id)
		}
		rounding, err := audioRounding(s.bytes/int64(align), a.streams[a.video].packets, rate, a.profile)
		if err != nil {
			return nil, fmt.Errorf("audio stream %02d: %w", id, err)
		}
		formats[id] = pcmFormat{rate, align, rounding}
	}
	return formats, nil
}

// Plan prepares a frame interval without writing; zero segmentLimit uses 1 GiB.
func (a *Source) Plan(start, end, segmentLimit int64) (*OutputPlan, error) {
	if start < 0 || end <= start || end > a.streams[a.video].packets {
		return nil, fmt.Errorf("invalid output frame interval [%d, %d)", start, end)
	}
	formats, err := a.writerAudioFormats()
	if err != nil {
		return nil, err
	}
	starts, ends := make([]int64, len(a.streams)), make([]int64, len(a.streams))
	for _, id := range a.audio {
		starts[id], err = audioBoundary(start, formats[id].rate, a.profile, formats[id].rounding)
		if err != nil {
			return nil, err
		}
		ends[id], err = audioBoundary(end, formats[id].rate, a.profile, formats[id].rounding)
		if err != nil {
			return nil, err
		}
		starts[id] *= int64(formats[id].align)
		ends[id] *= int64(formats[id].align)
	}
	var packets []aviPacket
	for _, packet := range a.packetRefs {
		if packet.stream == a.video {
			if packet.position >= start && packet.position < end {
				packets = append(packets, packet)
			}
			continue
		}
		align := int64(formats[packet.stream].align)
		if packet.size%align != 0 {
			return nil, fmt.Errorf("audio packet at %d is not sample-block aligned", packet.offset)
		}
		first := max(packet.position, starts[packet.stream])
		last := min(packet.position+packet.size, ends[packet.stream])
		if first < last {
			packet.offset += first - packet.position
			packet.size, packet.position = last-first, first
			packets = append(packets, packet)
		}
	}
	return layoutAVI(a, packets, formats, segmentLimit)
}

func chunkBytes(size int64) int64 { return 8 + size + (size & 1) }

func (p *OutputPlan) headers() (int64, error) {
	size := int64(12) + chunkBytes(p.source.mainChunk.size)
	for _, s := range p.source.streams {
		streamSize := int64(12) + chunkBytes(s.headerChunk.size) + chunkBytes(s.formatChunk.size)
		for _, c := range s.extra {
			streamSize += chunkBytes(c.size)
			if streamSize > p.limit {
				return 0, fmt.Errorf("stream headers exceed segment limit")
			}
		}
		if p.openDML {
			streamSize += chunkBytes(24 + 16*int64(p.indexCapacity))
		}
		size += streamSize
		if size > p.limit {
			return 0, fmt.Errorf("AVI headers exceed segment limit")
		}
	}
	if p.openDML {
		size += 12 + chunkBytes(248)
	}
	for _, c := range p.source.extra {
		size += chunkBytes(c.size)
		if size > p.limit {
			return 0, fmt.Errorf("AVI metadata exceeds segment limit")
		}
	}
	return size, nil
}

func layoutAVI(a *Source, packets []aviPacket, formats []pcmFormat, limit int64) (*OutputPlan, error) {
	if limit == 0 {
		limit = 1 << 30
	}
	if limit < 1 || limit > 1<<30 || len(formats) != len(a.streams) {
		return nil, fmt.Errorf("invalid writer configuration")
	}
	p := &OutputPlan{source: a, packets: packets, pcm: formats, limit: limit,
		lengths: make([]uint32, len(a.streams)), largest: make([]uint32, len(a.streams))}
	mediaBytes := int64(0)
	for _, packet := range packets {
		if err := a.ctx.Err(); err != nil {
			return nil, err
		}
		if packet.stream < 0 || packet.stream >= len(a.streams) || packet.size < 0 || packet.size > math.MaxInt32 {
			return nil, fmt.Errorf("invalid output packet")
		}
		i := sort.Search(len(a.packetRefs), func(i int) bool { return a.packetRefs[i].offset > packet.offset }) - 1
		if i < 0 {
			return nil, fmt.Errorf("output packet is outside validated media")
		}
		original := a.packetRefs[i]
		if original.stream != packet.stream || packet.offset-original.offset > original.size || packet.size > original.size-(packet.offset-original.offset) {
			return nil, fmt.Errorf("output packet at %d exceeds validated media", packet.offset)
		}
		units := int64(1)
		if packet.stream == a.video {
			if packet.offset != original.offset || packet.size != int64(a.profile.FrameSize) {
				return nil, fmt.Errorf("output must contain complete DV frames")
			}
		} else {
			align := int64(formats[packet.stream].align)
			if align == 0 || packet.size%align != 0 || (packet.offset-original.offset)%align != 0 {
				return nil, fmt.Errorf("output audio span is not sample-block aligned")
			}
			units = packet.size / align
		}
		if units > math.MaxUint32-int64(p.lengths[packet.stream]) {
			return nil, fmt.Errorf("stream length exceeds AVI header capacity")
		}
		p.lengths[packet.stream] += uint32(units)
		p.largest[packet.stream] = max(p.largest[packet.stream], uint32(packet.size))
		if mediaBytes > math.MaxInt64-chunkBytes(packet.size)-24 {
			return nil, fmt.Errorf("output size overflow")
		}
		mediaBytes += chunkBytes(packet.size)
	}
	for id, length := range p.lengths {
		if length == 0 {
			return nil, fmt.Errorf("output stream %02d would be empty", id)
		}
		if id != a.video {
			if _, err := audioRounding(int64(length), int64(p.lengths[a.video]), formats[id].rate, a.profile); err != nil {
				return nil, fmt.Errorf("output stream %02d duration does not match video: %w", id, err)
			}
		}
	}
	var err error
	p.headerSize, err = p.headers()
	if err != nil {
		return nil, err
	}
	if int64(len(packets)) > (math.MaxInt64-mediaBytes-32-p.headerSize)/16 {
		return nil, fmt.Errorf("output index size overflow")
	}
	classicSize := 12 + p.headerSize + 12 + mediaBytes + 8 + 16*int64(len(packets))
	if classicSize <= limit {
		p.size = classicSize
		p.segments = []aviSegment{{first: 0, end: len(packets), size: classicSize, mediaBytes: mediaBytes}}
		return p, nil
	}
	p.openDML, p.indexCapacity = true, 1
	for {
		p.headerSize, err = p.headers()
		if err != nil {
			return nil, err
		}
		p.segments, p.size = nil, 0
		first := 0
		for first < len(packets) {
			if err := a.ctx.Err(); err != nil {
				return nil, err
			}
			segment := aviSegment{first: first, end: first, offset: p.size, size: 24,
				counts: make([]int, len(a.streams)), durations: make([]uint32, len(a.streams))}
			if first == 0 {
				segment.size += p.headerSize + 8 // Legacy index in the first RIFF.
			}
			for segment.end < len(packets) {
				packet := packets[segment.end]
				additional := chunkBytes(packet.size) + 8
				if segment.counts[packet.stream] == 0 {
					additional += 32
				}
				if first == 0 {
					additional += 16
				}
				if segment.size+additional > limit {
					break
				}
				segment.size += additional
				segment.mediaBytes += chunkBytes(packet.size)
				segment.counts[packet.stream]++
				units := uint32(1)
				if packet.stream != a.video {
					units = uint32(packet.size / int64(formats[packet.stream].align))
				}
				segment.durations[packet.stream] += units
				segment.end++
			}
			if segment.end == first {
				return nil, fmt.Errorf("headers and media packet cannot fit segment limit")
			}
			if first == 0 && segment.counts[a.video] == 0 {
				return nil, fmt.Errorf("first RIFF cannot contain a DV frame under the segment limit")
			}
			if p.size > math.MaxInt64-segment.size {
				return nil, fmt.Errorf("output offset overflow")
			}
			p.size += segment.size
			p.segments = append(p.segments, segment)
			first = segment.end
		}
		if len(p.segments) <= p.indexCapacity {
			return p, nil
		}
		p.indexCapacity = len(p.segments)
	}
}

type aviWriter struct {
	ctx             context.Context
	f               *os.File
	plan            *OutputPlan
	offset          int64
	err             error
	buffer          []byte
	hashes          []hash.Hash
	packetOffsets   []int64
	lengthOffsets   []int64
	mainCountOffset int64
}

func (w *aviWriter) write(b []byte) {
	if w.err != nil {
		return
	}
	if w.err = w.ctx.Err(); w.err != nil {
		return
	}
	n, err := w.f.Write(b)
	w.offset += int64(n)
	if err != nil {
		w.err = err
	} else if n != len(b) {
		w.err = io.ErrShortWrite
	}
}

func (w *aviWriter) chunk(id string, size int64) {
	if len(id) != 4 || size < 0 || size > math.MaxUint32 {
		if w.err == nil {
			w.err = fmt.Errorf("unrepresentable output chunk %q (%d bytes)", id, size)
		}
		return
	}
	var b [8]byte
	copy(b[:4], id)
	binary.LittleEndian.PutUint32(b[4:], uint32(size))
	w.write(b[:])
}

func (w *aviWriter) data(id string, b []byte) {
	w.chunk(id, int64(len(b)))
	w.write(b)
	if len(b)&1 != 0 {
		w.write([]byte{0})
	}
}

func (w *aviWriter) copy(offset, size int64, digest hash.Hash) {
	for size > 0 && w.err == nil {
		n := min(size, int64(len(w.buffer)))
		if w.err = w.plan.source.read(w.buffer[:n], offset); w.err != nil {
			return
		}
		if digest != nil {
			_, _ = digest.Write(w.buffer[:n])
		}
		w.write(w.buffer[:n])
		offset, size = offset+n, size-n
	}
}

func (w *aviWriter) copyFrame(packet aviPacket) {
	if w.err != nil {
		return
	}
	b := w.buffer[:packet.size]
	if w.err = w.plan.source.read(b, packet.offset); w.err != nil {
		return
	}
	if w.err = validateDVFrame(b, packet.position, packet.offset); w.err != nil {
		return
	}
	_, _ = w.hashes[packet.stream].Write(b)
	w.write(b)
}

func (w *aviWriter) sourceChunk(c aviChunk, prefix []byte) {
	w.chunk(c.id, c.size)
	w.write(prefix)
	w.copy(c.offset+int64(len(prefix)), c.size-int64(len(prefix)), nil)
	if c.size&1 != 0 {
		w.write([]byte{0})
	}
}

func (p *OutputPlan) indexOffset(segment aviSegment, stream int) int64 {
	offset := segment.offset + 24 + segment.mediaBytes
	if segment.first == 0 {
		offset += p.headerSize
	}
	for id := range stream {
		if segment.counts[id] != 0 {
			offset += 32 + 8*int64(segment.counts[id])
		}
	}
	return offset
}

func (p *OutputPlan) packetID(stream int) string {
	suffix := "wb"
	if stream == p.source.video {
		suffix = "dc"
	}
	return fmt.Sprintf("%02d%s", stream, suffix)
}

func (w *aviWriter) headers() {
	p, a := w.plan, w.plan.source
	hdrlSize := p.headerSize
	for _, c := range a.extra {
		hdrlSize -= chunkBytes(c.size)
	}
	w.chunk("LIST", hdrlSize-8)
	w.write([]byte("hdrl"))
	main := bytes.Clone(a.main)
	binary.LittleEndian.PutUint32(main, uint32((uint64(a.profile.Scale)*1000000+uint64(a.profile.Rate)/2)/uint64(a.profile.Rate)))
	binary.LittleEndian.PutUint32(main[12:], 0x810|u32(main[12:])&0x100)
	binary.LittleEndian.PutUint32(main[16:], 0)
	binary.LittleEndian.PutUint32(main[20:], 0)
	largest := uint32(0)
	for _, size := range p.largest {
		largest = max(largest, size)
	}
	binary.LittleEndian.PutUint32(main[28:], largest)
	w.mainCountOffset = w.offset + 8 + 16
	w.sourceChunk(a.mainChunk, main)
	for id, s := range a.streams {
		if w.err != nil {
			return
		}
		size := int64(4) + chunkBytes(s.headerChunk.size) + chunkBytes(s.formatChunk.size)
		for _, c := range s.extra {
			size += chunkBytes(c.size)
		}
		if p.openDML {
			size += chunkBytes(24 + 16*int64(p.indexCapacity))
		}
		w.chunk("LIST", size)
		w.write([]byte("strl"))
		header := bytes.Clone(s.header)
		binary.LittleEndian.PutUint32(header[32:], 0)
		binary.LittleEndian.PutUint32(header[36:], p.largest[id])
		w.lengthOffsets[id] = w.offset + 8 + 32
		w.sourceChunk(s.headerChunk, header)
		w.sourceChunk(s.formatChunk, nil)
		for _, c := range s.extra {
			w.sourceChunk(c, nil)
		}
		if p.openDML {
			w.chunk("indx", 24+16*int64(p.indexCapacity))
			var index [24]byte
			binary.LittleEndian.PutUint16(index[:], 4)
			count := uint32(0)
			for _, segment := range p.segments {
				if segment.counts[id] != 0 {
					count++
				}
			}
			binary.LittleEndian.PutUint32(index[4:], count)
			copy(index[8:], p.packetID(id))
			w.write(index[:])
			for _, segment := range p.segments {
				if w.err != nil {
					return
				}
				if segment.counts[id] == 0 {
					continue
				}
				var entry [16]byte
				binary.LittleEndian.PutUint64(entry[:], uint64(p.indexOffset(segment, id)))
				binary.LittleEndian.PutUint32(entry[8:], uint32(32+8*segment.counts[id]))
				binary.LittleEndian.PutUint32(entry[12:], segment.durations[id])
				w.write(entry[:])
			}
			for n := int(count); n < p.indexCapacity && w.err == nil; n++ {
				w.write(make([]byte, 16))
			}
		}
	}
	if p.openDML {
		w.chunk("LIST", 4+chunkBytes(248))
		w.write([]byte("odml"))
		var dmlh [248]byte
		binary.LittleEndian.PutUint32(dmlh[:], p.lengths[a.video])
		w.data("dmlh", dmlh[:])
	}
	for _, c := range a.extra {
		w.sourceChunk(c, nil)
	}
}

func (p *OutputPlan) write(ctx context.Context, f *os.File) ([][]byte, error) {
	if sourceFile, ok := p.source.r.(*os.File); ok {
		input, err := sourceFile.Stat()
		if err != nil {
			return nil, err
		}
		output, err := f.Stat()
		if err != nil {
			return nil, err
		}
		if os.SameFile(input, output) {
			return nil, fmt.Errorf("destination aliases source")
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := f.Truncate(0); err != nil {
		return nil, fmt.Errorf("truncate temporary output: %w", err)
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return nil, err
	}
	w := aviWriter{ctx: ctx, f: f, plan: p, buffer: make([]byte, 256*1024), hashes: make([]hash.Hash, len(p.lengths)),
		packetOffsets: make([]int64, len(p.packets)), lengthOffsets: make([]int64, len(p.lengths))}
	for id := range w.hashes {
		w.hashes[id] = sha256.New()
	}
	written := make([]uint32, len(p.lengths))
	for number, segment := range p.segments {
		form := "AVIX"
		if number == 0 {
			form = "AVI "
		}
		w.chunk("RIFF", segment.size-8)
		w.write([]byte(form))
		if number == 0 {
			w.headers()
		}
		moviSize := int64(4) + segment.mediaBytes
		if p.openDML {
			for _, count := range segment.counts {
				if count != 0 {
					moviSize += 32 + 8*int64(count)
				}
			}
		}
		w.chunk("LIST", moviSize)
		w.write([]byte("movi"))
		base := w.offset
		for n := segment.first; n < segment.end && w.err == nil; n++ {
			packet := p.packets[n]
			w.chunk(p.packetID(packet.stream), packet.size)
			w.packetOffsets[n] = w.offset
			if packet.stream == p.source.video {
				w.copyFrame(packet)
			} else {
				w.copy(packet.offset, packet.size, w.hashes[packet.stream])
			}
			if packet.size&1 != 0 {
				w.write([]byte{0})
			}
			units := uint32(1)
			if packet.stream != p.source.video {
				units = uint32(packet.size / int64(p.pcm[packet.stream].align))
			}
			written[packet.stream] += units
		}
		if p.openDML {
			for id, count := range segment.counts {
				if count == 0 {
					continue
				}
				if w.offset != p.indexOffset(segment, id) && w.err == nil {
					w.err = fmt.Errorf("standard index offset disagrees with preflight")
				}
				w.chunk(fmt.Sprintf("ix%02d", id), 24+8*int64(count))
				var header [24]byte
				binary.LittleEndian.PutUint16(header[:], 2)
				header[3] = 1
				binary.LittleEndian.PutUint32(header[4:], uint32(count))
				copy(header[8:], p.packetID(id))
				binary.LittleEndian.PutUint64(header[12:], uint64(base))
				w.write(header[:])
				for n := segment.first; n < segment.end && w.err == nil; n++ {
					if p.packets[n].stream != id {
						continue
					}
					var entry [8]byte
					binary.LittleEndian.PutUint32(entry[:], uint32(w.packetOffsets[n]-base))
					binary.LittleEndian.PutUint32(entry[4:], uint32(p.packets[n].size))
					w.write(entry[:])
				}
			}
		}
		if number == 0 {
			w.chunk("idx1", 16*int64(segment.end-segment.first))
			for n := segment.first; n < segment.end && w.err == nil; n++ {
				packet := p.packets[n]
				var entry [16]byte
				copy(entry[:], p.packetID(packet.stream))
				if packet.stream == p.source.video {
					binary.LittleEndian.PutUint32(entry[4:], 0x10)
				}
				binary.LittleEndian.PutUint32(entry[8:], uint32(w.packetOffsets[n]-8-(base-4)))
				binary.LittleEndian.PutUint32(entry[12:], uint32(packet.size))
				w.write(entry[:])
			}
		}
		if w.offset != segment.offset+segment.size && w.err == nil {
			w.err = fmt.Errorf("RIFF size disagrees with preflight")
		}
		if w.err != nil {
			return nil, fmt.Errorf("write AVI: %w", w.err)
		}
	}
	for id, length := range p.lengths {
		if written[id] != length {
			return nil, fmt.Errorf("written stream length disagrees with preflight")
		}
		var b [4]byte
		binary.LittleEndian.PutUint32(b[:], length)
		if _, err := f.WriteAt(b[:], w.lengthOffsets[id]); err != nil {
			return nil, fmt.Errorf("finalize stream length: %w", err)
		}
	}
	frames := p.lengths[p.source.video]
	if p.openDML {
		frames = p.segments[0].durations[p.source.video]
	}
	var count [4]byte
	binary.LittleEndian.PutUint32(count[:], frames)
	if _, err := f.WriteAt(count[:], w.mainCountOffset); err != nil {
		return nil, fmt.Errorf("finalize main header: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := f.Sync(); err != nil {
		return nil, fmt.Errorf("flush AVI: %w", err)
	}
	digests := make([][]byte, len(w.hashes))
	for id, digest := range w.hashes {
		digests[id] = digest.Sum(nil)
	}
	return digests, nil
}

func (p *OutputPlan) verify(ctx context.Context, f *os.File, digests [][]byte) error {
	a, err := readAVI(ctx, f, p.source.yearStart, nil, true)
	if err != nil {
		return fmt.Errorf("read completed output: %w", err)
	}
	if a.size != p.size || a.dvType != p.source.dvType || a.profile != p.source.profile || len(a.warnings) != 0 || len(a.streams) != len(p.lengths) || a.openDML != p.openDML || len(a.movi) != len(p.segments) || len(a.packetRefs) != len(p.packets) {
		return fmt.Errorf("output format/index validation failed: %v", a.warnings)
	}
	buffer := make([]byte, 256*1024)
	firstFrames := p.lengths[a.video]
	if p.openDML {
		firstFrames = p.segments[0].durations[a.video]
	}
	if u32(a.main[16:]) != firstFrames || !bytes.Equal(a.main[32:], p.source.main[32:]) {
		return fmt.Errorf("output main header differs from plan")
	}
	if err := p.equalChunk(a, a.mainChunk, p.source.mainChunk, 56, buffer); err != nil {
		return err
	}
	if len(a.extra) != len(p.source.extra) {
		return fmt.Errorf("output file metadata count differs")
	}
	for i, c := range a.extra {
		if err := p.equalChunk(a, c, p.source.extra[i], 0, buffer); err != nil {
			return err
		}
	}
	for id, s := range a.streams {
		original := p.source.streams[id]
		if s.kind != original.kind || s.handler != original.handler || s.scale != original.scale || s.rate != original.rate || s.length != p.lengths[id] ||
			!bytes.Equal(s.header[:32], original.header[:32]) || !bytes.Equal(s.header[40:], original.header[40:]) || len(s.extra) != len(original.extra) {
			return fmt.Errorf("output stream %02d metadata differs", id)
		}
		if err := p.equalChunk(a, s.headerChunk, original.headerChunk, 56, buffer); err != nil {
			return err
		}
		if err := p.equalChunk(a, s.formatChunk, original.formatChunk, 0, buffer); err != nil {
			return err
		}
		for i, c := range s.extra {
			if err := p.equalChunk(a, c, original.extra[i], 0, buffer); err != nil {
				return err
			}
		}
	}
	actual := make([]hash.Hash, len(p.lengths))
	for id := range actual {
		actual[id] = sha256.New()
	}
	for i, packet := range a.packetRefs {
		if packet.stream != p.packets[i].stream || packet.size != p.packets[i].size {
			return fmt.Errorf("output packet order or size differs")
		}
		for offset := int64(0); offset < packet.size; {
			n := min(packet.size-offset, int64(len(buffer)))
			if err := a.read(buffer[:n], packet.offset+offset); err != nil {
				return err
			}
			_, _ = actual[packet.stream].Write(buffer[:n])
			offset += n
		}
	}
	for id, digest := range actual {
		if !bytes.Equal(digest.Sum(nil), digests[id]) {
			return fmt.Errorf("output stream %02d payload SHA-256 differs", id)
		}
		if id != a.video && a.streams[id].bytes != int64(p.lengths[id])*int64(p.pcm[id].align) {
			return fmt.Errorf("output audio sample count differs")
		}
	}
	return nil
}

func (p *OutputPlan) equalChunk(a *Source, output, source aviChunk, skip int64, buffer []byte) error {
	if output.id != source.id || output.size != source.size {
		return fmt.Errorf("output %q configuration chunk differs", source.id)
	}
	left, right := sha256.New(), sha256.New()
	for offset := skip; offset < output.size; {
		n := min(output.size-offset, int64(len(buffer)))
		if err := a.read(buffer[:n], output.offset+offset); err != nil {
			return err
		}
		_, _ = left.Write(buffer[:n])
		if err := p.source.read(buffer[:n], source.offset+offset); err != nil {
			return err
		}
		_, _ = right.Write(buffer[:n])
		offset += n
	}
	if !bytes.Equal(left.Sum(nil), right.Sum(nil)) {
		return fmt.Errorf("output %q configuration payload differs", source.id)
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
	digests, err := p.write(ctx, f)
	if err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	f, err = os.Open(name)
	if err != nil {
		return err
	}
	if err := p.verify(ctx, f, digests); err != nil {
		return err
	}
	if source, ok := p.source.r.(*os.File); ok {
		info, err := source.Stat()
		if err != nil {
			return err
		}
		if info.Size() != p.source.info.Size() || !info.ModTime().Equal(p.source.info.ModTime()) {
			return fmt.Errorf("source changed during output")
		}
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
