// Package media reads and writes DV25 AVI files without decoding their payloads.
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
