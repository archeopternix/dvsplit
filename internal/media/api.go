// Package media reads and writes DV25 AVI files without decoding their payloads.
//
// Reading traverses RIFF/AVIX media chunks using 64-bit offsets and bounded reads.
// Frame counts come from sequential traversal, independent of optional indexes.
// Legacy idx1 and OpenDML index layouts, references, and durations are checked;
// malformed optional indexes and declared-count disagreements produce warnings.
// Invalid container boundaries, incomplete DV packets, ambiguous stream layouts,
// and inconsistent profiles fail explicitly. Profiles come from validated VAUX
// source packs; the first frame may lack one, but some frame must supply it.
// Type-1 requires an iavs DVSD stream without separate audio; Type-2 requires one
// vids DVSD stream and separate auds streams.
//
// Metadata is collected from every subcode, VAUX, and AAUX metadata region.
// Consistent VAUX date/time takes precedence over subcode, then audio fallback.
// Fallback counterparts must agree with already selected date/time components.
// Conflicting copies invalidate that source's field; disagreement between VAUX
// and subcode is reported separately. Missing or invalid metadata does not stop
// traversal. Calendar, BCD, frame, and NTSC drop-frame labels are validated.
// Two-digit years default to 1970-2069; recording fields have no assigned timezone.
//
// Exports preserve complete DV payloads, stream order/configuration, and recognized
// INFO, strn, strd, and vprp metadata while rebuilding headers and indexes.
// Source padding and other optional chunks are not copied. Buffered DV frames
// undergo full DIF block identifier checks; payloads and concealment flags are
// never repaired. Small outputs use classic AVI; larger ones use OpenDML RIFF/AVIX
// segments capped at 1 GiB. Planning retains packet references and index state,
// using memory proportional to packet count rather than media payload size.
//
// Separate Type-2 audio must be PCM or extensible PCM with unambiguous timing.
// Declared and payload sample totals must agree, with video/audio durations
// differing by strictly less than one sample. Shared interval boundaries use
// consistent rounding to preserve the source endpoint without lost/duplicate
// samples; each exported interval has less than one sample of duration error.
//
// Output is finalized and flushed to a temporary destination file, then reopened
// to validate streams, lengths, packet order, indexes, and separate DV/audio
// SHA-256 hashes. Publication uses a hard link to avoid overwriting a raced target;
// explicit overwrite uses rename after verification. Unsupported filesystems fail
// explicitly. Cancellation/failure removes temporary output, preserving existing
// destinations. Source aliases, symlinks, and directory targets are rejected.
package media

import (
	"context"
	"fmt"
	"os"
	"strings"
)

// ReadOptions controls metadata interpretation, frame visits, and packet retention.
type ReadOptions struct {
	YearStart     int
	RetainPackets bool
	VisitFrame    func(Frame) error
}

// Frame describes a traversed DV frame; its source is validated before Open returns.
type Frame struct {
	Stream   int
	Number   int64
	Offset   int64
	Profile  Profile
	Metadata Metadata
}

// Format describes the validated source format using rational timing.
type Format struct {
	Container string `json:"container"`
	Codec     string `json:"codec"`
	DVType    int    `json:"dv_type"`
	System    string `json:"system"`
	Width     uint32 `json:"width"`
	Height    uint32 `json:"height"`
	FPSNum    uint32 `json:"fps_num"`
	FPSDen    uint32 `json:"fps_den"`
	Frames    int64  `json:"frames"`
}

// Summary is a snapshot that remains usable after closing its source.
type Summary struct {
	Source           string
	YearStart        int
	Format           Format
	Profile          Profile
	VideoStream      int
	AudioStreams     []int
	IndexDescription string
	Metadata         MetadataSummary
	Warnings         []string
}

// Open validates a source and retains its read-only handle until Close.
func Open(ctx context.Context, path string, options ReadOptions) (*Source, error) {
	if options.YearStart == 0 {
		options.YearStart = 1970
	}
	if options.YearStart < 1 || options.YearStart > 9900 {
		return nil, fmt.Errorf("year window must lie within years 1-9999")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("open source: %w", err)
	}
	a, err := readAVI(ctx, f, options.YearStart, options.VisitFrame, options.RetainPackets)
	if err != nil {
		_ = f.Close()
		return nil, err
	}
	return a, nil
}

// Close releases the source file handle.
func (a *Source) Close() error {
	if f, ok := a.r.(*os.File); ok {
		return f.Close()
	}
	return nil
}

// Summary returns independent descriptive values, without exposing parser state.
func (a *Source) Summary() Summary {
	v, p := a.streams[a.video], a.profile
	container := "AVI"
	if a.openDML {
		container = "OpenDML AVI"
	}
	return Summary{
		Source: a.r.(*os.File).Name(), YearStart: a.yearStart,
		Format:  Format{container, strings.ToLower(v.handler), a.dvType, p.System, p.Width, p.Height, p.Rate, p.Scale, v.packets},
		Profile: p, VideoStream: a.video, AudioStreams: append([]int{}, a.audio...),
		IndexDescription: a.indexDescription,
		Metadata:         v.metadata, Warnings: append([]string{}, a.warnings...),
	}
}

// ByteSize reports the complete planned output size, including headers and indexes.
func (p *OutputPlan) ByteSize() int64 { return p.size }
