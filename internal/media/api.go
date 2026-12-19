// Package media reads and writes DV25 AVI and supported HDV MPEG transport streams
// without decoding their payloads. Content selects the reader; extensions are hints.
// HDV metadata and cut constraints are described in transport.go/transportwrite.go.
//
// # DV25 AVI inspection
//
// gompeg/avi and gompeg/dv validate the container and DV frame structure.
// The reader traverses the entire source to count frames and collect metadata,
// including trailing INFO chunks. It reports optional index problems and
// declared frame count discrepancies as warnings. Scene detection uses the
// observed frames regardless of the input index.
//
// Metadata is collected from every subcode, VAUX, and AAUX metadata region.
// SMPTE timecode comes from subcode. Recording date and time prefer VAUX,
// then subcode, then AAUX.
// Fallback counterparts must agree with already selected date/time components.
// Conflicting copies invalidate that source's field; disagreement between VAUX
// and subcode is reported separately. Missing or invalid metadata does not stop
// traversal. Calendar, BCD, frame, and NTSC drop-frame labels are validated.
// Two-digit years default to 1970-2069; recording fields have no assigned timezone.
//
// # DV25 AVI export
//
// Exports preserve complete DV payloads, stream order/configuration, and recognized
// INFO, strn, strd, and vprp metadata while rebuilding headers and indexes.
// Source padding and unknown optional chunks are not copied. Planning retains
// packet references, so memory use scales with packet count. Preflight validates
// the writer configuration and selected intervals without filesystem writes.
//
// Separate Type-2 audio must be PCM or extensible PCM with unambiguous timing.
// Declared and payload sample totals must agree, with video/audio durations
// differing by strictly less than one sample. Shared interval boundaries use
// consistent rounding to preserve the source endpoint without lost/duplicate
// samples; each exported interval has less than one sample of duration error.
//
// # Verification and publication
//
// AVI output is finalized and flushed to a temporary destination file, then reopened
// to validate streams, lengths, packet order, indexes, and separate DV/audio
// SHA-256 hashes. HDV uses its own transport stream verification.
//
// Both formats use a hard link to prevent overwriting a file created after
// preflight. Explicit overwrite uses rename after verification. Unsupported filesystems fail
// explicitly. Cancellation/failure removes temporary output, preserving existing
// destinations. Source aliases, symlinks, and directory targets are rejected.
package media

import (
	"context"
	"fmt"
	"os"
)

// ReadOptions controls metadata interpretation, frame visits, and packet retention.
type ReadOptions struct {
	YearStart     int
	RetainPackets bool
	VisitFrame    func(Frame) error
}

// Frame describes a traversed video frame; its source is validated before Open returns.
// HDV offsets refer to containing transport packets and metadata has GOP precision.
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
	DVType    int    `json:"dv_type,omitempty"`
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
	Transport        *TransportInfo `json:"transport,omitempty"`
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
	kind, packetSize, err := detectContainer(ctx, f)
	var a *Source
	if err == nil {
		if kind == "AVI" {
			a, err = readAVI(ctx, f, options)
		} else {
			a, err = readTransport(ctx, f, packetSize, options)
		}
	}
	if err != nil {
		_ = f.Close()
		return nil, err
	}
	if warning := extensionWarning(path, kind); warning != "" {
		a.summary.Warnings = append(a.summary.Warnings, warning)
	}
	return a, nil
}

// Close releases the source file handle.
func (a *Source) Close() error {
	return a.f.Close()
}

// Summary returns independent descriptive values, without exposing parser state.
func (a *Source) Summary() Summary {
	s := a.summary
	s.AudioStreams = append([]int{}, s.AudioStreams...)
	s.Warnings = append([]string{}, s.Warnings...)
	if s.Transport != nil {
		info := *s.Transport
		info.Streams = append([]TransportStream{}, info.Streams...)
		s.Transport = &info
	}
	return s
}
