// Package app coordinates inspection, scene detection, and lossless exports.
// Scan and Split share destination preflight and exact frame-interval planning.
// Sources remain read-only. Exports run sequentially and retain completed
// files on failure. The media package handles temporary output cleanup.
//
// # Output planning
//
// Scan previews output files and returns the first preflight error. Simulate
// reports the full plan and the individual problems it finds, including
// destination conflicts. A simulation can contain blocked scenes. Split repeats
// preflight before creating output directories and publishes verified scenes.
// Scene intervals use an exclusive end frame. HDV intervals retain the media
// package's GOP alignment and camera metadata precision.
//
// # Filename patterns
//
// The pattern describes a basename. The detected format supplies the extension,
// either .avi or .m2t. <name> inserts the source basename without its final
// extension. A run of zeros gives the minimum width of the one-based scene
// number in export order. The recording timestamp supplies yyyy, yy, MM, dd,
// hh, mm, and ss. The sss token adds 000 padding for second-resolution
// recordings. Without a recording timestamp, date and time tokens expand to
// unknown. Recording times carry no assumed timezone.
//
// Tokens match case-sensitively and longest first. Single quotes delimit literal
// text. Two consecutive single quotes represent one literal quote. Substituted
// values are inserted as text. Path separators, drive prefixes, and unknown
// angle-bracket placeholders are rejected. Invalid filename characters are
// replaced with hyphens. Preflight rejects empty or reserved names and checks
// for case-insensitive collisions, source aliases, and unsafe destinations.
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
	return split(ctx, path, options, nil, scanOperation)
}

// Simulate inspects a source without creating files or directories. It keeps
// planning after individual preflight problems and records them in PreflightIssues.
func Simulate(ctx context.Context, path string, options SplitOptions) (*SplitResult, error) {
	return split(ctx, path, options, nil, simulationOperation)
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
