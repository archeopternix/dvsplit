// Package app coordinates inspection, scene detection, and lossless exports.
package app

import (
	"context"
	"fmt"
	"time"

	"dvsplit/internal/media"
	"dvsplit/internal/scenes"
)

// ScanOptions controls recording metadata interpretation and scene detection.
type ScanOptions struct {
	YearStart int
	Mode      string
	Threshold time.Duration
}

// ScanResult contains scene intervals and an independent inspection snapshot.
type ScanResult struct {
	Source     string         `json:"source"`
	Format     media.Format   `json:"format"`
	Scenes     []scenes.Scene `json:"scenes"`
	Warnings   []string       `json:"warnings"`
	Inspection media.Summary  `json:"-"`
}

// Inspect validates and describes a source, closing it before returning.
func Inspect(ctx context.Context, path string, yearStart int) (media.Summary, error) {
	a, err := media.Open(ctx, path, media.ReadOptions{YearStart: yearStart})
	if err != nil {
		return media.Summary{}, err
	}
	defer a.Close()
	return a.Summary(), nil
}

// Scan detects scenes and closes the source before returning.
func Scan(ctx context.Context, path string, options ScanOptions) (ScanResult, error) {
	a, summary, detected, err := openScan(ctx, path, options, false)
	if err != nil {
		return ScanResult{}, err
	}
	defer a.Close()
	return ScanResult{path, summary.Format, detected, summary.Warnings, summary}, nil
}

func openScan(ctx context.Context, path string, options ScanOptions, retain bool) (*media.Source, media.Summary, []scenes.Scene, error) {
	if options.Mode == "" {
		options.Mode = "auto"
	}
	config := scenes.Options{Mode: options.Mode, Threshold: options.Threshold}
	if options.Threshold < 0 || (options.Mode != "auto" && options.Mode != "datecode" && options.Mode != "timecode") {
		return nil, media.Summary{}, nil, fmt.Errorf("invalid scene detection options")
	}
	detectors := make(map[int]*scenes.Detector)
	a, err := media.Open(ctx, path, media.ReadOptions{YearStart: options.YearStart, RetainPackets: retain,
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
		summary.Warnings = append(summary.Warnings, "no valid SMPTE timecode; timecode detection unavailable")
	}
	return a, summary, result.Scenes, nil
}
