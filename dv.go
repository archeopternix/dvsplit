package main

import (
	"context"
	"fmt"
	"io"
	"time"
)

type dvProfile struct {
	system    string
	width     uint32
	height    uint32
	rate      uint32
	scale     uint32
	frameSize uint32
}

func dvHeaderProfile(header []byte, size uint32) (dvProfile, error) {
	// DSF in the DIF header identifies the television system independently of size.
	if header[0]&0xe0 != 0 || header[1]>>4 != 0 || header[2] != 0 {
		return dvProfile{}, fmt.Errorf("invalid first DIF header")
	}
	p := dvProfile{"NTSC", 720, 480, 30000, 1001, 120000}
	if header[3]&0x80 != 0 {
		p = dvProfile{"PAL", 720, 576, 25, 1, 144000}
	}
	if size != p.frameSize {
		return dvProfile{}, fmt.Errorf("%s DV25 frame requires %d bytes, got %d", p.system, p.frameSize, size)
	}
	return p, nil
}

func readDVProfile(r io.ReaderAt, offset int64, size uint32) (dvProfile, error) {
	var header [4]byte
	if size < uint32(len(header)) {
		return dvProfile{}, fmt.Errorf("incomplete DV frame (%d bytes)", size)
	}
	if _, err := r.ReadAt(header[:], offset); err != nil {
		return dvProfile{}, fmt.Errorf("read DIF header: %w", err)
	}
	p, err := dvHeaderProfile(header[:], size)
	if err != nil {
		return dvProfile{}, err
	}
	// Only VAUX pack slots are examined, never arbitrary compressed payload bytes.
	// If the first sequence has no source pack, try the remaining sequences.
	var vaux [3 * 80]byte
	for sequence := 0; sequence < int(size)/(150*80); sequence++ {
		if _, err := r.ReadAt(vaux[:], offset+int64(sequence*150*80+3*80)); err != nil {
			return dvProfile{}, fmt.Errorf("read DV VAUX: %w", err)
		}
		found := false
		for block := 0; block < 3; block++ {
			b := vaux[block*80 : (block+1)*80]
			if b[0]>>5 != 2 || b[1]>>4 != byte(sequence) || b[2] != byte(block) {
				return dvProfile{}, fmt.Errorf("invalid VAUX DIF block %d", block)
			}
			for pos := 3; pos+5 <= len(b); pos += 5 {
				pack := b[pos : pos+5]
				if pack[0] != 0x60 {
					continue
				}
				if pack[3]&0x1f != 0 || (pack[3]&0x20 != 0) != (header[3]&0x80 != 0) {
					return dvProfile{}, fmt.Errorf("unsupported or inconsistent DV VAUX source profile")
				}
				found = true
			}
		}
		if found {
			return p, nil
		}
	}
	return dvProfile{}, fmt.Errorf("cannot establish DV25 profile: VAUX source pack missing")
}

const (
	dvRecordingDate = iota
	dvRecordingTime
	dvTimecode
)

// Dates and clocks retain recorded wall-clock fields, without a timezone.
type dvDate struct{ year, month, day int }

type dvTime struct {
	hours, minutes, seconds int
	frames                  int // -1 means recording time has only second precision.
	drop                    bool
}

type dvValue struct {
	date  dvDate
	clock dvTime
}

func (v dvValue) text(field int) string {
	if field == dvRecordingDate {
		return fmt.Sprintf("%04d-%02d-%02d", v.date.year, v.date.month, v.date.day)
	}
	c := v.clock
	s := fmt.Sprintf("%02d:%02d:%02d", c.hours, c.minutes, c.seconds)
	if c.frames >= 0 {
		separator := ":"
		if c.drop {
			separator = ";"
		}
		s += fmt.Sprintf("%s%02d", separator, c.frames)
	}
	return s
}

type dvField struct {
	value                                               dvValue
	valid, invalid, conflict                            bool
	subcodeDisagreement, subcodeFallback, audioFallback bool
}

type dvMetadata [3]dvField

// agree permits second-precision copies alongside copies with a frame number.
func (v dvValue) agree(other dvValue) bool {
	a, b := v.clock, other.clock
	return v.date == other.date && a.hours == b.hours && a.minutes == b.minutes &&
		a.seconds == b.seconds && a.drop == b.drop &&
		(a.frames == b.frames || a.frames == -1 || b.frames == -1)
}

func (f *dvField) add(value dvValue) {
	if f.conflict {
		return
	}
	if f.valid && !f.value.agree(value) {
		f.valid, f.conflict = false, true
		return
	}
	if !f.valid || f.value.clock.frames == -1 {
		f.value = value
	}
	f.valid = true
}

// dvBCD returns -1 for an unavailable field and -2 for invalid BCD or range.
func dvBCD(b, mask byte, maximum int) int {
	b &= mask
	if b == mask {
		return -1
	}
	n := int(b>>4)*10 + int(b&15)
	if b&15 > 9 || b>>4 > 9 || n > maximum {
		return -2
	}
	return n
}

func (m *dvMetadata) pack(pack []byte, profile dvProfile, yearStart int) {
	field := dvRecordingDate
	switch pack[0] {
	case 0x13:
		field = dvTimecode
	case 0x62, 0x52:
	case 0x63, 0x53:
		field = dvRecordingTime
	default:
		return
	}
	f := &m[field]
	var value dvValue
	if field == dvRecordingDate {
		d := dvDate{dvBCD(pack[4], 0xff, 99), dvBCD(pack[3], 0x1f, 12), dvBCD(pack[2], 0x3f, 31)}
		if d.year == -2 || d.month == -2 || d.day == -2 || d.month == 0 || d.day == 0 {
			f.invalid = true
			return
		}
		if d.year < 0 || d.month < 0 || d.day < 0 {
			return
		}
		d.year = yearStart + (d.year-yearStart%100+100)%100
		// time.Date normalizes invalid calendar dates; use it only for validation.
		date := time.Date(d.year, time.Month(d.month), d.day, 0, 0, 0, 0, time.UTC)
		if date.Month() != time.Month(d.month) || date.Day() != d.day {
			f.invalid = true
			return
		}
		value.date = d
	} else {
		maximum := 29
		if profile.system == "PAL" {
			maximum = 24
		}
		c := dvTime{
			hours: dvBCD(pack[4], 0x3f, 23), minutes: dvBCD(pack[3], 0x7f, 59),
			seconds: dvBCD(pack[2], 0x7f, 59), frames: dvBCD(pack[1], 0x3f, maximum),
		}
		if c.hours == -2 || c.minutes == -2 || c.seconds == -2 || c.frames == -2 {
			f.invalid = true
			return
		}
		if c.hours < 0 || c.minutes < 0 || c.seconds < 0 || (field == dvTimecode && c.frames < 0) {
			return
		}
		if field == dvTimecode {
			// This bit is arbitrary in PAL; only NTSC assigns drop-frame meaning.
			c.drop = profile.system == "NTSC" && pack[1]&0x40 != 0
			if c.drop && c.minutes%10 != 0 && c.seconds == 0 && c.frames < 2 {
				f.invalid = true
				return
			}
		}
		value.clock = c
	}
	f.add(value)
}

func dvDIFID(b []byte, section, sequence, block int) error {
	if int(b[0]>>5) != section || int(b[1]>>4) != sequence || int(b[2]) != block {
		return fmt.Errorf("invalid DIF ID %02x %02x %02x; expected section %d, sequence %d, block %d", b[0], b[1], b[2], section, sequence, block)
	}
	return nil
}

func readDVMetadata(ctx context.Context, r io.ReaderAt, offset int64, profile dvProfile, yearStart int) (dvMetadata, error) {
	var vaux, subcode, audio dvMetadata
	if yearStart < 1 || yearStart > 9900 {
		return vaux, fmt.Errorf("year window must lie within years 1-9999")
	}
	// Six initial DIF blocks contain the header, subcode, and VAUX. Audio
	// blocks are interleaved with video; only their ID and AAUX pack are read.
	var prefix [6 * 80]byte
	var aaux [8]byte
	for sequence := 0; sequence < int(profile.frameSize)/(150*80); sequence++ {
		if err := ctx.Err(); err != nil {
			return vaux, err
		}
		base := offset + int64(sequence*150*80)
		if _, err := r.ReadAt(prefix[:], base); err != nil {
			return vaux, fmt.Errorf("read metadata at offset %d: %w", base, err)
		}
		for block := 0; block < 6; block++ {
			b := prefix[block*80 : (block+1)*80]
			section, number := 0, 0
			if block == 1 || block == 2 {
				section, number = 1, block-1
			} else if block >= 3 {
				section, number = 2, block-3
			}
			if err := dvDIFID(b, section, sequence, number); err != nil {
				return vaux, fmt.Errorf("metadata at offset %d: %w", base+int64(block*80), err)
			}
			switch section {
			case 0:
				if (b[3]&0x80 != 0) != (profile.system == "PAL") {
					return vaux, fmt.Errorf("DIF system changes at offset %d", base)
				}
			case 1:
				for pos := 6; pos < 6+6*8; pos += 8 {
					// Subcode packs also carry recording metadata on some cameras.
					pack := b[pos : pos+5]
					switch pack[0] {
					case 0x13, 0x62, 0x63:
						subcode.pack(pack, profile, yearStart)
					case 0x52, 0x53:
						audio.pack(pack, profile, yearStart)
					}
				}
			case 2:
				for pos := 3; pos+5 <= len(b); pos += 5 {
					pack := b[pos : pos+5]
					if pack[0] == 0x60 && (pack[3]&0x1f != 0 || (pack[3]&0x20 != 0) != (profile.system == "PAL")) {
						return vaux, fmt.Errorf("inconsistent DV25 VAUX source at offset %d", base+int64(block*80+pos))
					}
					if pack[0] == 0x62 || pack[0] == 0x63 {
						vaux.pack(pack, profile, yearStart)
					}
				}
			}
		}
		for block := 0; block < 9; block++ {
			pos := base + int64((6+block*16)*80)
			if err := ctx.Err(); err != nil {
				return vaux, err
			}
			if _, err := r.ReadAt(aaux[:], pos); err != nil {
				return vaux, fmt.Errorf("read AAUX at offset %d: %w", pos, err)
			}
			if err := dvDIFID(aaux[:], 3, sequence, block); err != nil {
				return vaux, fmt.Errorf("AAUX at offset %d: %w", pos, err)
			}
			if aaux[3] == 0x52 || aaux[3] == 0x53 {
				audio.pack(aaux[3:], profile, yearStart)
			}
		}
	}
	result := vaux
	result[dvTimecode] = subcode[dvTimecode]
	for field := dvRecordingDate; field <= dvRecordingTime; field++ {
		v, s, a := vaux[field], subcode[field], audio[field]
		result[field].invalid = v.invalid || s.invalid || a.invalid
		result[field].conflict = v.conflict || s.conflict || a.conflict
		// Subcode may update a frame later than VAUX at a second transition.
		result[field].subcodeDisagreement = v.valid && s.valid && !v.value.agree(s.value)
	}
	for priority, source := range [2]dvMetadata{subcode, audio} {
		for field := dvRecordingDate; field <= dvRecordingTime; field++ {
			candidate := source[field]
			if result[field].valid || !candidate.valid {
				continue
			}
			// Cross-check the counterpart before mixing recording sources.
			other := dvRecordingTime - field
			if result[other].valid && (!source[other].valid || !result[other].value.agree(source[other].value)) {
				continue
			}
			result[field].value, result[field].valid = candidate.value, true
			result[field].subcodeFallback = priority == 0
			result[field].audioFallback = priority == 1
		}
	}
	return result, nil
}

type dvCount struct{ count, first int64 }

func (c *dvCount) add(frame int64) {
	if c.count == 0 {
		c.first = frame
	}
	c.count++
}

type dvFieldSummary struct {
	valid                                               int64
	first                                               dvValue
	firstFrame                                          int64
	missing, invalid, conflict                          dvCount
	subcodeDisagreement, subcodeFallback, audioFallback dvCount
}

type dvSummary [3]dvFieldSummary

func (s *dvSummary) add(metadata dvMetadata, frame int64) {
	for field, m := range metadata {
		f := &s[field]
		if m.valid {
			if f.valid == 0 {
				f.first, f.firstFrame = m.value, frame
			}
			f.valid++
		} else if !m.invalid && !m.conflict {
			f.missing.add(frame)
		}
		if m.invalid {
			f.invalid.add(frame)
		}
		if m.conflict {
			f.conflict.add(frame)
		}
		if m.subcodeDisagreement {
			f.subcodeDisagreement.add(frame)
		}
		if m.subcodeFallback {
			f.subcodeFallback.add(frame)
		}
		if m.audioFallback {
			f.audioFallback.add(frame)
		}
	}
}
