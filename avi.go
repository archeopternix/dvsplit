package main

import (
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"os"
	"strings"
)

type aviChunk struct {
	id     string
	offset int64 // Payload offset; the chunk header is eight bytes earlier.
	size   int64
	next   int64
}

type aviStream struct {
	kind, handler        string
	scale, rate, length  uint32
	format               []byte
	header               []byte
	formatChunk          aviChunk
	headerChunk          aviChunk
	extra                []aviChunk
	packets, bytes       int64
	first                aviChunk
	metadata             dvSummary
	detector             *sceneDetector
	hasHeader, hasFormat bool
}

type aviRange struct{ start, end int64 }

type aviIndex struct {
	chunk  aviChunk
	stream int
}

type aviReader struct {
	ctx              context.Context
	r                io.ReaderAt
	size             int64
	streams          []aviStream
	main             []byte
	movi             []aviRange
	indexes          []aviIndex
	openDML          bool
	headerSeen       bool
	dmlFrames        uint32
	video, dvType    int
	audio            []int
	profile          dvProfile
	indexDescription string
	warnings         []string
	yearStart        int
	scan             *scanOptions
	retain           bool
	packetRefs       []aviPacket
	mainChunk        aviChunk
	extra            []aviChunk
	info             os.FileInfo
}

// readAVI leaves the source handle owned by the caller.
func readAVI(ctx context.Context, f *os.File, yearStart int, scan *scanOptions, retain bool) (*aviReader, error) {
	info, err := f.Stat()
	if err != nil {
		return nil, fmt.Errorf("stat source: %w", err)
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("source must be a regular AVI file")
	}
	a := &aviReader{ctx: ctx, r: f, size: info.Size(), video: -1, yearStart: yearStart, scan: scan, retain: retain, info: info}
	for pos := int64(0); pos < a.size; {
		c, err := a.chunk(pos, a.size)
		if err != nil {
			return nil, err
		}
		if c.id != "RIFF" || c.size < 4 {
			return nil, fmt.Errorf("expected RIFF at offset %d", pos)
		}
		var form [4]byte
		if err := a.read(form[:], c.offset); err != nil {
			return nil, err
		}
		expected := "AVI "
		if pos != 0 {
			expected = "AVIX"
			a.openDML = true
		}
		if string(form[:]) != expected {
			return nil, fmt.Errorf("unsupported RIFF form %q at offset %d; expected %q", form, pos, expected)
		}
		if err := a.walk(c.offset+4, c.offset+c.size, "riff", -1, 0); err != nil {
			return nil, err
		}
		pos = c.next
	}
	if len(a.main) == 0 || !a.headerSeen || len(a.movi) == 0 {
		return nil, fmt.Errorf("missing AVI header or movi list")
	}
	if err := a.validateStreams(); err != nil {
		return nil, err
	}
	v := &a.streams[a.video]
	if v.packets == 0 {
		return nil, fmt.Errorf("DV stream contains no frames")
	}
	p, err := readDVProfile(a.r, v.first.offset, uint32(v.first.size))
	if err != nil {
		return nil, fmt.Errorf("DV frame at offset %d: %w", v.first.offset, err)
	}
	a.profile = p
	if uint64(v.rate)*uint64(p.scale) != uint64(p.rate)*uint64(v.scale) {
		return nil, fmt.Errorf("AVI frame rate %d/%d disagrees with %s DV (%d/%d)", v.rate, v.scale, p.system, p.rate, p.scale)
	}
	if u32(a.main[32:]) != p.width || u32(a.main[36:]) != p.height {
		return nil, fmt.Errorf("AVI main dimensions disagree with %s DV (%dx%d)", p.system, p.width, p.height)
	}
	if v.kind == "vids" && (u32(v.format[4:]) != p.width || u32(v.format[8:]) != p.height) {
		return nil, fmt.Errorf("AVI video format dimensions disagree with DV profile")
	}
	if v.bytes != v.packets*int64(p.frameSize) {
		return nil, fmt.Errorf("DV packet sizes disagree with profile")
	}
	if int64(v.length) != v.packets {
		a.warnings = append(a.warnings, fmt.Sprintf("stream declares %d frames; traversed %d", v.length, v.packets))
	}
	// In OpenDML, avih may describe only the first RIFF segment.
	declared := u32(a.main[16:])
	if a.dmlFrames != 0 {
		declared = a.dmlFrames
	}
	if (!a.openDML || a.dmlFrames != 0) && int64(declared) != v.packets {
		a.warnings = append(a.warnings, fmt.Sprintf("container declares %d frames; traversed %d", declared, v.packets))
	}
	a.inspectIndexes()
	if a.scan != nil {
		if err := v.detector.finish(v.packets); err != nil {
			return nil, err
		}
		if a.scan.mode != "timecode" && v.detector.recordedFrames == 0 {
			a.warnings = append(a.warnings, "no complete recording date/time; datecode detection unavailable")
		}
		if a.scan.mode != "datecode" && v.detector.timecodeFrames == 0 {
			a.warnings = append(a.warnings, "no valid SMPTE timecode; timecode detection unavailable")
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return a, nil
}

func u32(b []byte) uint32 { return binary.LittleEndian.Uint32(b) }

func (a *aviReader) read(b []byte, offset int64) error {
	if err := a.ctx.Err(); err != nil {
		return err
	}
	if offset < 0 || offset > a.size || int64(len(b)) > a.size-offset {
		return fmt.Errorf("read outside source at offset %d", offset)
	}
	if _, err := a.r.ReadAt(b, offset); err != nil {
		return fmt.Errorf("read at offset %d: %w", offset, err)
	}
	return nil
}

func (a *aviReader) chunk(pos, end int64) (aviChunk, error) {
	var b [8]byte
	if pos < 0 || end > a.size || end-pos < 8 {
		return aviChunk{}, fmt.Errorf("truncated chunk header at offset %d", pos)
	}
	if err := a.read(b[:], pos); err != nil {
		return aviChunk{}, err
	}
	size := int64(u32(b[4:]))
	if size > end-pos-8 || size+(size&1) > end-pos-8 {
		return aviChunk{}, fmt.Errorf("chunk %q at offset %d exceeds its container (size %d, including padding)", b[:4], pos, size)
	}
	return aviChunk{string(b[:4]), pos + 8, size, pos + 8 + size + (size & 1)}, nil
}

func (a *aviReader) prefix(c aviChunk, size int) ([]byte, error) {
	if c.size < int64(size) {
		return nil, fmt.Errorf("short %q chunk at offset %d: need %d bytes, got %d", c.id, c.offset-8, size, c.size)
	}
	b := make([]byte, size)
	if err := a.read(b, c.offset); err != nil {
		return nil, err
	}
	return b, nil
}

func (a *aviReader) walk(start, end int64, parent string, stream, depth int) error {
	if depth > 32 {
		return fmt.Errorf("RIFF LIST nesting exceeds 32 levels at offset %d", start)
	}
	for pos := start; pos < end; {
		c, err := a.chunk(pos, end)
		if err != nil {
			return err
		}
		if c.id == "LIST" {
			b, err := a.prefix(c, 4)
			if err != nil {
				return err
			}
			kind := string(b)
			if a.retain && kind == "INFO" && parent == "riff" {
				a.extra = append(a.extra, c)
			}
			if (parent == "movi" || parent == "rec ") && kind != "rec " {
				return fmt.Errorf("unsupported media LIST %q at offset %d", kind, pos)
			}
			childStream := stream
			switch kind {
			case "hdrl":
				if parent != "riff" || a.headerSeen || len(a.movi) != 0 {
					return fmt.Errorf("duplicate or misplaced hdrl list at offset %d", pos)
				}
				a.headerSeen = true
			case "strl":
				if parent != "hdrl" || len(a.streams) >= 100 {
					return fmt.Errorf("unsupported stream list at offset %d", pos)
				}
				childStream = len(a.streams)
				a.streams = append(a.streams, aviStream{})
			case "movi":
				if parent != "riff" || !a.headerSeen {
					return fmt.Errorf("misplaced movi list at offset %d", pos)
				}
				a.movi = append(a.movi, aviRange{c.offset + 4, c.offset + c.size})
			case "rec ":
				if parent != "movi" && parent != "rec " {
					return fmt.Errorf("misplaced record list at offset %d", pos)
				}
			case "odml":
				if parent != "hdrl" {
					return fmt.Errorf("misplaced odml list at offset %d", pos)
				}
				a.openDML = true
			}
			if err := a.walk(c.offset+4, c.offset+c.size, kind, childStream, depth+1); err != nil {
				return err
			}
		} else {
			if err := a.parseChunk(c, parent, stream); err != nil {
				return err
			}
		}
		pos = c.next
	}
	return nil
}

func (a *aviReader) parseChunk(c aviChunk, parent string, stream int) error {
	switch {
	case c.id == "avih" && parent == "hdrl":
		if a.main != nil {
			return fmt.Errorf("duplicate AVI main header")
		}
		b, err := a.prefix(c, 56)
		if err != nil {
			return err
		}
		a.main, a.mainChunk = b, c
	case c.id == "strh" && parent == "strl":
		s := &a.streams[stream]
		if s.hasHeader {
			return fmt.Errorf("duplicate stream header %02d", stream)
		}
		b, err := a.prefix(c, 56)
		if err != nil {
			return err
		}
		s.kind, s.handler = string(b[:4]), string(b[4:8])
		s.scale, s.rate, s.length = u32(b[20:]), u32(b[24:]), u32(b[32:])
		s.hasHeader = true
		s.header, s.headerChunk = b, c
	case c.id == "strf" && parent == "strl":
		s := &a.streams[stream]
		if !s.hasHeader || s.hasFormat {
			return fmt.Errorf("missing preceding strh or duplicate strf in stream %02d", stream)
		}
		n := 16
		if s.kind == "iavs" {
			n = 32
		} else if s.kind == "vids" {
			n = 40
		}
		b, err := a.prefix(c, n)
		if err != nil {
			return err
		}
		s.format, s.hasFormat = b, true
		s.formatChunk = c
		if s.kind == "vids" && (u32(b) < 40 || int64(u32(b)) > c.size) {
			return fmt.Errorf("invalid BITMAPINFOHEADER size in stream %02d", stream)
		}
	case (c.id == "strn" || c.id == "strd" || c.id == "vprp") && parent == "strl":
		if a.retain {
			a.streams[stream].extra = append(a.streams[stream].extra, c)
		}
	case c.id == "dmlh" && parent == "odml":
		b, err := a.prefix(c, 4)
		if err != nil {
			return err
		}
		a.dmlFrames = u32(b)
	case c.id == "idx1" && parent == "riff":
		a.indexes = append(a.indexes, aviIndex{c, -1})
	case c.id == "indx" && parent == "strl":
		a.openDML = true
		a.indexes = append(a.indexes, aviIndex{c, stream})
	case strings.HasPrefix(c.id, "ix") && (parent == "riff" || parent == "movi" || parent == "rec "):
		a.openDML = true
		a.indexes = append(a.indexes, aviIndex{c, -1})
	case parent == "movi" || parent == "rec ":
		id, suffix, ok := streamChunkID(c.id)
		if !ok {
			if c.id == "JUNK" || c.id == "PAD " {
				return nil
			}
			return fmt.Errorf("unsupported media chunk %q at offset %d", c.id, c.offset-8)
		}
		if id >= len(a.streams) || !a.streams[id].hasHeader {
			return fmt.Errorf("media chunk %q references undeclared stream at offset %d", c.id, c.offset-8)
		}
		s := &a.streams[id]
		if (s.kind == "iavs" || s.kind == "vids") && (suffix == "dc" || suffix == "db") {
			if c.size != 120000 && c.size != 144000 {
				return fmt.Errorf("unsupported DV packet size %d at offset %d; complete DV25 frames required", c.size, c.offset)
			}
			if s.packets != 0 && s.first.size != c.size {
				return fmt.Errorf("DV frame size changes at offset %d", c.offset)
			}
			header, err := a.prefix(c, 4)
			if err != nil {
				return err
			}
			profile, err := dvHeaderProfile(header, uint32(c.size))
			if err != nil {
				return fmt.Errorf("DV packet at offset %d: %w", c.offset, err)
			}
			metadata, err := readDVMetadata(a.ctx, a.r, c.offset, profile, a.yearStart)
			if err != nil {
				return fmt.Errorf("DV frame %d at offset %d: %w", s.packets, c.offset, err)
			}
			s.metadata.add(metadata, s.packets)
			if a.scan != nil {
				if s.detector == nil {
					s.detector = &sceneDetector{options: *a.scan, profile: profile}
				}
				s.detector.add(s.packets, metadata)
			}
		} else if s.kind != "auds" || suffix != "wb" {
			return fmt.Errorf("unsupported chunk %q for stream type %q", c.id, s.kind)
		}
		if s.packets == 0 {
			s.first = c
		}
		if a.retain {
			position := s.bytes
			if s.kind != "auds" {
				position = s.packets
			}
			a.packetRefs = append(a.packetRefs, aviPacket{id, c.offset, c.size, position})
		}
		s.packets++
		s.bytes += c.size
	}
	return nil
}

func streamChunkID(id string) (int, string, bool) {
	if len(id) != 4 || id[0] < '0' || id[0] > '9' || id[1] < '0' || id[1] > '9' {
		return 0, "", false
	}
	return int(id[0]-'0')*10 + int(id[1]-'0'), id[2:], true
}

func (a *aviReader) validateStreams() error {
	if int64(u32(a.main[24:])) != int64(len(a.streams)) {
		return fmt.Errorf("AVI stream count disagrees with stream lists")
	}
	for id, s := range a.streams {
		if !s.hasHeader || !s.hasFormat || s.scale == 0 || s.rate == 0 {
			return fmt.Errorf("missing or invalid headers/timebase in stream %02d", id)
		}
		switch s.kind {
		case "iavs", "vids":
			if a.video != -1 {
				return fmt.Errorf("ambiguous layout: multiple video streams")
			}
			if !strings.EqualFold(s.handler, "dvsd") {
				return fmt.Errorf("unsupported codec %q in stream %02d; DVSD required", s.handler, id)
			}
			if s.kind == "vids" && !strings.EqualFold(string(s.format[16:20]), "dvsd") {
				return fmt.Errorf("unsupported or inconsistent video compression %q", s.format[16:20])
			}
			a.video = id
		case "auds":
			if binary.LittleEndian.Uint16(s.format[2:]) == 0 || u32(s.format[4:]) == 0 || binary.LittleEndian.Uint16(s.format[12:]) == 0 {
				return fmt.Errorf("invalid audio format in stream %02d", id)
			}
			if s.packets == 0 {
				return fmt.Errorf("separate audio stream %02d contains no packets", id)
			}
			a.audio = append(a.audio, id)
		default:
			return fmt.Errorf("unsupported stream type %q in stream %02d", s.kind, id)
		}
	}
	if a.video == -1 {
		return fmt.Errorf("no DV video stream")
	}
	a.dvType = 2
	if a.streams[a.video].kind == "iavs" {
		a.dvType = 1
		if len(a.audio) != 0 {
			return fmt.Errorf("ambiguous layout: interleaved Type-1 stream with separate audio")
		}
	} else if len(a.audio) == 0 {
		return fmt.Errorf("unsupported layout: Type-2 video without separate audio")
	}
	return nil
}

func (a *aviReader) inspectIndexes() {
	legacy, odml := false, false
	for _, index := range a.indexes {
		var err error
		if index.chunk.id == "idx1" {
			err = a.checkLegacyIndex(index.chunk)
			legacy = legacy || err == nil
		} else {
			err = a.checkOpenDMLIndex(index)
			odml = odml || err == nil
		}
		if err != nil {
			a.warnings = append(a.warnings, fmt.Sprintf("index %q at offset %d ignored: %v", index.chunk.id, index.chunk.offset-8, err))
		}
	}
	kinds := []string{}
	if legacy {
		kinds = append(kinds, "Legacy idx1")
	}
	if odml {
		kinds = append(kinds, "OpenDML")
	}
	a.indexDescription = "None usable; sequential traversal"
	if len(kinds) != 0 {
		a.indexDescription = strings.Join(kinds, " + ") + " (references checked; frames counted sequentially)"
	}
}

func (a *aviReader) mediaReference(offset int64, size uint32, id string) error {
	for _, span := range a.movi {
		if offset < span.start || offset >= span.end {
			continue
		}
		c, err := a.chunk(offset, span.end)
		if err != nil {
			return err
		}
		if c.id != id || c.size != int64(size) {
			return fmt.Errorf("reference at %d does not match %q (%d bytes)", offset, id, size)
		}
		return nil
	}
	return fmt.Errorf("index reference at %d lies outside movi", offset)
}

func (a *aviReader) checkLegacyIndex(c aviChunk) error {
	if c.size == 0 || c.size%16 != 0 {
		return fmt.Errorf("invalid or empty idx1 entry array")
	}
	// Writers use either absolute offsets or offsets relative to movi's type/data.
	bases := []int64{0}
	for _, span := range a.movi {
		if span.end <= c.offset-8 {
			bases = []int64{0, span.start - 4, span.start}
		}
	}
	var failure error
	furthest := int64(-1)
	for _, base := range bases {
		valid := true
		for pos := int64(0); pos < c.size; pos += 16 {
			var entry [16]byte
			if err := a.read(entry[:], c.offset+pos); err != nil {
				return err
			}
			id, flags := string(entry[:4]), u32(entry[4:])
			targetID := id
			if flags&1 != 0 {
				targetID = "LIST" // AVIIF_LIST entries refer to record lists.
			}
			relative := int64(u32(entry[8:]))
			size := u32(entry[12:])
			var err error
			if relative > a.size-base {
				err = fmt.Errorf("reference outside source")
			} else if id == "7Fxx" && flags == 0 && size == 0 {
				err = a.checkLegacyIndexMarker(base + relative)
			} else {
				err = a.mediaReference(base+relative, size, targetID)
			}
			if err != nil {
				// Retain the failure from the offset convention that matched most entries.
				if pos > furthest {
					furthest = pos
					failure = fmt.Errorf("idx1 entry %d (ID %q, flags %#x, offset %d, base %d, size %d): %w", pos/16, id, flags, relative, base, size, err)
				}
				valid = false
				break
			}
		}
		if valid {
			return nil
		}
	}
	return failure
}

func (a *aviReader) checkLegacyIndexMarker(offset int64) error {
	// Blumau.avi contains a zero-sized 7Fxx entry pointing to a standard index.
	// Accept it only when the target is a traversed and validated index chunk.
	for _, index := range a.indexes {
		if index.chunk.offset-8 != offset || !strings.HasPrefix(index.chunk.id, "ix") {
			continue
		}
		header, err := a.prefix(index.chunk, 4)
		if err != nil {
			return err
		}
		if header[3] != 1 {
			return fmt.Errorf("7Fxx target is not a standard OpenDML index")
		}
		return a.checkOpenDMLIndex(index)
	}
	return fmt.Errorf("7Fxx target at %d is not a traversed OpenDML index", offset)
}

func (a *aviReader) checkOpenDMLIndex(index aviIndex) error {
	c := index.chunk
	b, err := a.prefix(c, 24)
	if err != nil {
		return err
	}
	stride := int64(binary.LittleEndian.Uint16(b)) * 4
	count := int64(u32(b[4:]))
	id := string(b[8:12])
	stream, suffix, ok := streamChunkID(id)
	if !ok || stream >= len(a.streams) || (suffix != "dc" && suffix != "db" && suffix != "wb") || (index.stream >= 0 && stream != index.stream) {
		return fmt.Errorf("invalid index stream chunk ID %q", id)
	}
	if c.id != "indx" && c.id != fmt.Sprintf("ix%02d", stream) {
		return fmt.Errorf("index chunk name disagrees with stream ID")
	}
	if b[2] != 0 || b[3] > 1 || (b[3] == 0 && stride != 16) || (b[3] == 1 && stride != 8) {
		return fmt.Errorf("unsupported OpenDML index type/subtype/entry width")
	}
	if count == 0 || count > (c.size-24)/stride {
		return fmt.Errorf("invalid or empty OpenDML entry array")
	}
	base := binary.LittleEndian.Uint64(b[12:20])
	for n := int64(0); n < count; n++ {
		var entry [16]byte
		if err := a.read(entry[:stride], c.offset+24+n*stride); err != nil {
			return err
		}
		if b[3] == 1 {
			relative := uint64(u32(entry[:]))
			if base > uint64(a.size) || relative > uint64(a.size)-base || base+relative < 8 {
				return fmt.Errorf("standard index offset outside source")
			}
			if err := a.mediaReference(int64(base+relative)-8, u32(entry[4:])&0x7fffffff, id); err != nil {
				return err
			}
		} else {
			offset := binary.LittleEndian.Uint64(entry[:])
			if offset > uint64(a.size) {
				return fmt.Errorf("superindex offset outside source")
			}
			target, err := a.chunk(int64(offset), a.size)
			if err != nil {
				return err
			}
			if target.id != fmt.Sprintf("ix%02d", stream) || int64(u32(entry[8:])) != target.size+8 {
				return fmt.Errorf("superindex target chunk or size mismatch")
			}
			h, err := a.prefix(target, 24)
			if err != nil {
				return err
			}
			if h[3] != 1 || string(h[8:12]) != id {
				return fmt.Errorf("superindex target is not a matching standard index")
			}
			// Require a target discovered by RIFF traversal, not an index-shaped payload.
			found := false
			for _, candidate := range a.indexes {
				if candidate.chunk.offset == target.offset {
					found = true
					break
				}
			}
			if !found {
				return fmt.Errorf("superindex target is not a traversed index chunk")
			}
			if err := a.checkOpenDMLIndex(aviIndex{target, stream}); err != nil {
				return fmt.Errorf("superindex target: %w", err)
			}
			duration, known, err := a.standardIndexDuration(target, h, stream)
			if err != nil {
				return err
			}
			if known && duration != uint64(u32(entry[12:])) {
				return fmt.Errorf("superindex duration disagrees with standard index")
			}
		}
	}
	return nil
}

// Called after the standard index's layout and references have been checked.
func (a *aviReader) standardIndexDuration(c aviChunk, header []byte, stream int) (uint64, bool, error) {
	count := u32(header[4:])
	s := a.streams[stream]
	if s.kind != "auds" {
		return uint64(count), true, nil
	}
	unit := u32(s.header[44:])
	if unit == 0 {
		return 0, false, nil
	}
	duration := uint64(0)
	for n := uint32(0); n < count; n++ {
		var size [4]byte
		if err := a.read(size[:], c.offset+24+int64(n)*8+4); err != nil {
			return 0, false, err
		}
		bytes := u32(size[:]) & 0x7fffffff
		if bytes%unit != 0 {
			return 0, false, fmt.Errorf("standard audio index entry is not sample aligned")
		}
		duration += uint64(bytes / unit)
	}
	return duration, true, nil
}
