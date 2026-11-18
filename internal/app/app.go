// Package app coordinates inspection, scene detection, and lossless exports.
// Scan and Split share destination preflight and exact frame-interval planning.
// Sources remain read-only; exports run sequentially, retaining completed files
// on failure while the media package removes incomplete temporary outputs.
package app

import (
	"context"
	"fmt"
	"time"

	"dvsplit/internal/media"
	"dvsplit/internal/scenes"
)

// ScanOptions controls scene detection.
type ScanOptions struct {
	Mode      string
	Threshold time.Duration
}

// Scan inspects the source and preflights outputs without creating files or directories.
func Scan(ctx context.Context, path string, options SplitOptions) (*SplitResult, error) {
	return split(ctx, path, options, nil, true)
}

func openScan(ctx context.Context, path string, options ScanOptions) (*media.Source, media.Summary, []scenes.Scene, error) {
	if options.Mode == "" {
		options.Mode = "auto"
	}
	config := scenes.Options{Mode: options.Mode, Threshold: options.Threshold}
	if options.Threshold < 0 || (options.Mode != "auto" && options.Mode != "datecode" && options.Mode != "timecode") {
		return nil, media.Summary{}, nil, fmt.Errorf("invalid scene detection options")
	}
	detectors := make(map[int]*scenes.Detector)
	a, err := media.Open(ctx, path, media.ReadOptions{RetainPackets: true,
		VisitFrame: func(frame media.Frame) error {
			d := detectors[frame.Stream]
			if d == nil {
				var err error
				d, err = scenes.New(frame.Profile, config)
				if err != nil {
					return err
				}
				detectors[frame.Stream] = d
			}
			d.Add(frame.Number, frame.Metadata)
			return nil
		}})
	if err != nil {
		return nil, media.Summary{}, nil, err
	}
	summary := a.Summary()
	d := detectors[summary.VideoStream]
	if d == nil {
		_ = a.Close()
		return nil, media.Summary{}, nil, fmt.Errorf("scene detection received no frames")
	}
	result, err := d.Finish(summary.Format.Frames)
	if err != nil {
		_ = a.Close()
		return nil, media.Summary{}, nil, err
	}
	if options.Mode != "timecode" && result.RecordedFrames == 0 {
		summary.Warnings = append(summary.Warnings, "no complete recording date/time; datecode detection unavailable")
	}
	if options.Mode != "datecode" && result.TimecodeFrames == 0 {
		warning := "no valid SMPTE timecode; timecode detection unavailable"
		if summary.Transport != nil {
			warning = "no frame-aligned tape timecode; HDV timecode detection unavailable"
		}
		summary.Warnings = append(summary.Warnings, warning)
	}
	return a, summary, result.Scenes, nil
}
