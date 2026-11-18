package media

import (
	"context"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/archeopternix/gompeg/avi"
)

// Source owns a validated, read-only source and optional payload references.
// Packet data is discarded after metadata extraction, never retained as media.
type Source struct {
	ctx        context.Context
	f          *os.File
	info       os.FileInfo
	header     avi.Header
	inspection avi.Inspection
	summary    Summary
	packets    []packetRef
	retain     bool
	transport  *transportSource
}

type packetRef struct {
	stream                           int
	offset, size, position, duration int64
	confirmed                        bool
}

func readAVI(ctx context.Context, f *os.File, options ReadOptions) (*Source, error) {
	info, err := f.Stat()
	if err != nil {
		return nil, fmt.Errorf("stat source: %w", err)
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("source must be a regular AVI file")
	}
	r, err := avi.NewReader(ctx, f, info.Size())
	if err != nil {
		return nil, err
	}
	defer r.Close()
	a := &Source{ctx: ctx, f: f, info: info, retain: options.RetainPackets}
	s := Summary{Source: f.Name(), YearStart: options.YearStart, AudioStreams: []int{}, Warnings: []string{}}
	for i, stream := range r.Streams() {
		if stream.Kind.String() == "auds" {
			s.AudioStreams = append(s.AudioStreams, i)
		} else {
			s.VideoStream = i
		}
	}
	for {
		packet, err := r.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		confirmed := false
		if packet.Stream == s.VideoStream {
			if packet.Position == 0 {
				p := r.Inspection().Profile
				s.Profile = Profile{p.System, uint32(p.Width), uint32(p.Height), uint32(p.FrameRate.Num), uint32(p.FrameRate.Den), uint32(p.FrameSize)}
			}
			metadata, found := readDVMetadata(packet.Data, s.Profile, options.YearStart)
			confirmed = found
			s.Metadata.add(metadata, packet.Position)
			if options.VisitFrame != nil {
				if err := options.VisitFrame(Frame{packet.Stream, packet.Position, packet.Offset, s.Profile, metadata}); err != nil {
					return nil, fmt.Errorf("DV frame %d at offset %d: %w", packet.Position, packet.Offset, err)
				}
			}
		}
		if a.retain {
			a.packets = append(a.packets, packetRef{packet.Stream, packet.Offset, int64(len(packet.Data)), packet.Position, packet.Duration, confirmed})
		}
	}
	a.inspection = r.Inspection()
	if !a.inspection.Complete {
		return nil, fmt.Errorf("source validation did not complete")
	}
	// INFO may follow movi and indexes; only the final snapshot is complete.
	a.header = r.Header()
	p := s.Profile
	container := "AVI"
	if a.inspection.OpenDML {
		container = "OpenDML AVI"
	}
	s.Format = Format{container, strings.ToLower(a.header.Streams[s.VideoStream].Handler.String()), a.inspection.DVType,
		p.System, p.Width, p.Height, p.Rate, p.Scale, a.inspection.Frames}
	s.IndexDescription = a.inspection.IndexStatus.String()
	for _, d := range a.inspection.Diagnostics {
		s.Warnings = append(s.Warnings, fmt.Sprintf("%s (offset %d, stream %d): %s", d.Code, d.Offset, d.Stream, d.Message))
	}
	if n := a.inspection.SuppressedDiagnostics; n > 0 {
		s.Warnings = append(s.Warnings, fmt.Sprintf("%d additional AVI diagnostics suppressed", n))
	}
	a.summary = s
	return a, nil
}
