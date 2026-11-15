package media

import (
	"context"
	"fmt"
	"io"
	"time"
)

// Profile describes one supported DV25 system and its rational frame rate.
type Profile struct {
	System    string
	Width     uint32
	Height    uint32
	Rate      uint32
	Scale     uint32
	FrameSize uint32
}

func dvHeaderProfile(header []byte, size uint32) (Profile, error) {
	// DSF in the DIF header identifies the television system independently of size.
	if header[0]&0xe0 != 0 || header[1]>>4 != 0 || header[2] != 0 {
		return Profile{}, fmt.Errorf("invalid first DIF header")
	}
	p := Profile{"NTSC", 720, 480, 30000, 1001, 120000}
	if header[3]&0x80 != 0 {
		p = Profile{"PAL", 720, 576, 25, 1, 144000}
	}
	if size != p.FrameSize {
		return Profile{}, fmt.Errorf("%s DV25 frame requires %d bytes, got %d", p.System, p.FrameSize, size)
	}
	return p, nil
}

// Metadata field indexes.
const (
	RecordingDate = iota
	RecordingTime
	TimecodeField
)

// Date retains recorded calendar fields without a timezone.
type Date struct{ Year, Month, Day int }

// Clock retains recorded wall-clock or SMPTE fields without a timezone.
type Clock struct {
	Hours, Minutes, Seconds int
	Frames                  int // -1 means recording time has only second precision.
	Drop                    bool
}

// Value holds the calendar or clock value of a metadata pack.
type Value struct {
	Date  Date
	Clock Clock
}

// Text formats a value with its recorded precision.
func (v Value) Text(field int) string {
	if field == RecordingDate {
		return fmt.Sprintf("%04d-%02d-%02d", v.Date.Year, v.Date.Month, v.Date.Day)
	}
	c := v.Clock
	s := fmt.Sprintf("%02d:%02d:%02d", c.Hours, c.Minutes, c.Seconds)
	if c.Frames >= 0 {
		separator := ":"
		if c.Drop {
			separator = ";"
		}
		s += fmt.Sprintf("%s%02d", separator, c.Frames)
	}
	return s
}

// Field records the selected value and diagnostics across redundant packs.
type Field struct {
	Value                                               Value
	Valid, Invalid, Conflict                            bool
	SubcodeDisagreement, SubcodeFallback, AudioFallback bool
}

// Metadata contains recording date, recording time, and SMPTE timecode.
type Metadata [3]Field

// agree permits second-precision copies alongside copies with a frame number.
func (v Value) agree(other Value) bool {
	a, b := v.Clock, other.Clock
	return v.Date == other.Date && a.Hours == b.Hours && a.Minutes == b.Minutes &&
		a.Seconds == b.Seconds && a.Drop == b.Drop &&
		(a.Frames == b.Frames || a.Frames == -1 || b.Frames == -1)
}

func (f *Field) add(value Value) {
	if f.Conflict {
		return
	}
	if f.Valid && !f.Value.agree(value) {
		f.Valid, f.Conflict = false, true
		return
	}
	if !f.Valid || f.Value.Clock.Frames == -1 {
		f.Value = value
	}
	f.Valid = true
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

func (m *Metadata) pack(pack []byte, profile Profile, yearStart int) {
	field := RecordingDate
	switch pack[0] {
	case 0x13:
		field = TimecodeField
	case 0x62, 0x52:
	case 0x63, 0x53:
		field = RecordingTime
	default:
		return
	}
	f := &m[field]
	var value Value
	if field == RecordingDate {
		d := Date{dvBCD(pack[4], 0xff, 99), dvBCD(pack[3], 0x1f, 12), dvBCD(pack[2], 0x3f, 31)}
		if d.Year == -2 || d.Month == -2 || d.Day == -2 || d.Month == 0 || d.Day == 0 {
			f.Invalid = true
			return
		}
		if d.Year < 0 || d.Month < 0 || d.Day < 0 {
			return
		}
		d.Year = yearStart + (d.Year-yearStart%100+100)%100
		// time.Date normalizes invalid calendar dates; use it only for validation.
		date := time.Date(d.Year, time.Month(d.Month), d.Day, 0, 0, 0, 0, time.UTC)
		if date.Month() != time.Month(d.Month) || date.Day() != d.Day {
			f.Invalid = true
			return
		}
		value.Date = d
	} else {
		maximum := 29
		if profile.System == "PAL" {
			maximum = 24
		}
		c := Clock{
			Hours: dvBCD(pack[4], 0x3f, 23), Minutes: dvBCD(pack[3], 0x7f, 59),
			Seconds: dvBCD(pack[2], 0x7f, 59), Frames: dvBCD(pack[1], 0x3f, maximum),
		}
		if c.Hours == -2 || c.Minutes == -2 || c.Seconds == -2 || c.Frames == -2 {
			f.Invalid = true
			return
		}
		if c.Hours < 0 || c.Minutes < 0 || c.Seconds < 0 || (field == TimecodeField && c.Frames < 0) {
			return
		}
		if field == TimecodeField {
			// This bit is arbitrary in PAL; only NTSC assigns drop-frame meaning.
			c.Drop = profile.System == "NTSC" && pack[1]&0x40 != 0
			if c.Drop && c.Minutes%10 != 0 && c.Seconds == 0 && c.Frames < 2 {
				f.Invalid = true
				return
			}
		}
		value.Clock = c
	}
	f.add(value)
}

func dvDIFID(b []byte, section, sequence, block int) error {
	if int(b[0]>>5) != section || int(b[1]>>4) != sequence || int(b[2]) != block {
		return fmt.Errorf("invalid DIF ID %02x %02x %02x; expected section %d, sequence %d, block %d", b[0], b[1], b[2], section, sequence, block)
	}
	return nil
}

// Check IDs while an export frame is already buffered. Payload status and
// concealment flags remain untouched; this does not decode compressed video.
func validateDVFrame(frame []byte, number, offset int64) error {
	for sequence := 0; sequence < len(frame)/(150*80); sequence++ {
		for block := range 150 {
			section, id := 0, 0
			switch {
			case block == 1 || block == 2:
				section, id = 1, block-1
			case block >= 3 && block < 6:
				section, id = 2, block-3
			case block >= 6 && (block-6)%16 == 0:
				section, id = 3, (block-6)/16
			case block >= 6:
				section, id = 4, ((block-6)/16)*15+(block-6)%16-1
			}
			pos := (sequence*150 + block) * 80
			if err := dvDIFID(frame[pos:], section, sequence, id); err != nil {
				return fmt.Errorf("source frame %d at offset %d, sequence %d block %d: %w", number, offset+int64(pos), sequence, block, err)
			}
		}
	}
	return nil
}

func readDVMetadata(ctx context.Context, r io.ReaderAt, offset int64, profile Profile, yearStart int) (Metadata, bool, error) {
	var vaux, subcode, audio Metadata
	var sourceFound bool
	if yearStart < 1 || yearStart > 9900 {
		return vaux, false, fmt.Errorf("year window must lie within years 1-9999")
	}
	// Six initial DIF blocks contain the header, subcode, and VAUX. Audio
	// blocks are interleaved with video; only their ID and AAUX pack are read.
	var prefix [6 * 80]byte
	var aaux [8]byte
	for sequence := 0; sequence < int(profile.FrameSize)/(150*80); sequence++ {
		if err := ctx.Err(); err != nil {
			return vaux, false, err
		}
		base := offset + int64(sequence*150*80)
		if _, err := r.ReadAt(prefix[:], base); err != nil {
			return vaux, false, fmt.Errorf("read metadata at offset %d: %w", base, err)
		}
		for block := range 6 {
			b := prefix[block*80 : (block+1)*80]
			section, number := 0, 0
			if block == 1 || block == 2 {
				section, number = 1, block-1
			} else if block >= 3 {
				section, number = 2, block-3
			}
			if err := dvDIFID(b, section, sequence, number); err != nil {
				return vaux, false, fmt.Errorf("metadata at offset %d: %w", base+int64(block*80), err)
			}
			switch section {
			case 0:
				if (b[3]&0x80 != 0) != (profile.System == "PAL") {
					return vaux, false, fmt.Errorf("DIF system changes at offset %d", base)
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
					if pack[0] == 0x60 {
						sourceFound = true
					}
					if pack[0] == 0x60 && (pack[3]&0x1f != 0 || (pack[3]&0x20 != 0) != (profile.System == "PAL")) {
						return vaux, false, fmt.Errorf("inconsistent DV25 VAUX source at offset %d", base+int64(block*80+pos))
					}
					if pack[0] == 0x62 || pack[0] == 0x63 {
						vaux.pack(pack, profile, yearStart)
					}
				}
			}
		}
		for block := range 9 {
			pos := base + int64((6+block*16)*80)
			if err := ctx.Err(); err != nil {
				return vaux, false, err
			}
			if _, err := r.ReadAt(aaux[:], pos); err != nil {
				return vaux, false, fmt.Errorf("read AAUX at offset %d: %w", pos, err)
			}
			if err := dvDIFID(aaux[:], 3, sequence, block); err != nil {
				return vaux, false, fmt.Errorf("AAUX at offset %d: %w", pos, err)
			}
			if aaux[3] == 0x52 || aaux[3] == 0x53 {
				audio.pack(aaux[3:], profile, yearStart)
			}
		}
	}
	result := vaux
	result[TimecodeField] = subcode[TimecodeField]
	for field := RecordingDate; field <= RecordingTime; field++ {
		v, s, a := vaux[field], subcode[field], audio[field]
		result[field].Invalid = v.Invalid || s.Invalid || a.Invalid
		result[field].Conflict = v.Conflict || s.Conflict || a.Conflict
		// Subcode may update a frame later than VAUX at a second transition.
		result[field].SubcodeDisagreement = v.Valid && s.Valid && !v.Value.agree(s.Value)
	}
	for priority, source := range [2]Metadata{subcode, audio} {
		for field := RecordingDate; field <= RecordingTime; field++ {
			candidate := source[field]
			if result[field].Valid || !candidate.Valid {
				continue
			}
			// Cross-check the counterpart before mixing recording sources.
			other := RecordingTime - field
			if result[other].Valid && (!source[other].Valid || !result[other].Value.agree(source[other].Value)) {
				continue
			}
			result[field].Value, result[field].Valid = candidate.Value, true
			result[field].SubcodeFallback = priority == 0
			result[field].AudioFallback = priority == 1
		}
	}
	return result, sourceFound, nil
}

// Count reports occurrences and their first source frame.
type Count struct{ Count, First int64 }

func (c *Count) add(frame int64) {
	if c.Count == 0 {
		c.First = frame
	}
	c.Count++
}

// FieldSummary aggregates validity and redundancy diagnostics across frames.
type FieldSummary struct {
	Valid                                               int64
	First                                               Value
	FirstFrame                                          int64
	Missing, Invalid, Conflict                          Count
	SubcodeDisagreement, SubcodeFallback, AudioFallback Count
}

// MetadataSummary contains summaries in the same field order as Metadata.
type MetadataSummary [3]FieldSummary

func (s *MetadataSummary) add(metadata Metadata, frame int64) {
	for field, m := range metadata {
		f := &s[field]
		if m.Valid {
			if f.Valid == 0 {
				f.First, f.FirstFrame = m.Value, frame
			}
			f.Valid++
		} else if !m.Invalid && !m.Conflict {
			f.Missing.add(frame)
		}
		if m.Invalid {
			f.Invalid.add(frame)
		}
		if m.Conflict {
			f.Conflict.add(frame)
		}
		if m.SubcodeDisagreement {
			f.SubcodeDisagreement.add(frame)
		}
		if m.SubcodeFallback {
			f.SubcodeFallback.add(frame)
		}
		if m.AudioFallback {
			f.AudioFallback.add(frame)
		}
	}
}

// Position converts a validated SMPTE label to its frame position and day length.
func (c Clock) Position(profile Profile) (position, day int64) {
	fps := int64(30)
	if profile.System == "PAL" {
		fps = 25
	}
	position = int64(c.Hours*3600+c.Minutes*60+c.Seconds)*fps + int64(c.Frames)
	day = 24 * 3600 * fps
	if c.Drop {
		minutes := int64(c.Hours*60 + c.Minutes)
		position -= 2 * (minutes - minutes/10)
		day -= 2 * (24*60 - 24*6)
	}
	return position, day
}
