package app

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode"

	"dvsplit/internal/media"
	"dvsplit/internal/scenes"
)

// SplitOptions controls lossless exports and destination handling.
type SplitOptions struct {
	ScanOptions
	Output      string
	MinDuration time.Duration
	Overwrite   bool
}

// SplitScene reports the publication state of one interval.
type SplitScene struct {
	scenes.Scene
	OutputFile string `json:"output_file"`
	Status     string `json:"status"`
	Verified   bool   `json:"verified"`
}

// SplitResult includes every planned output, including those not started after a failure.
type SplitResult struct {
	Source     string         `json:"source"`
	Output     string         `json:"output"`
	Format     media.Format   `json:"format"`
	Scenes     []SplitScene   `json:"scenes"`
	Warnings   []string       `json:"warnings"`
	Error      *string        `json:"error"`
	Detected   int            `json:"-"`
	Inspection *media.Summary `json:"inspection,omitempty"`
}

// Progress is emitted after planning and before and after each export.
// Returning an error from the callback stops further work.
type Progress struct {
	Stage           string
	Inspection      media.Summary
	Detected, Total int
	MinDuration     time.Duration
	Scene           SplitScene
	Bytes           int64
}

func sceneFilename(source string, s scenes.Scene) string {
	stem := ""
	if s.Recorded != nil {
		stem = strings.ReplaceAll(strings.ReplaceAll(*s.Recorded, "T", "_"), ":", "")
	} else {
		base := filepath.Base(source)
		stem = strings.TrimSuffix(base, filepath.Ext(base))
		stem = strings.Map(func(r rune) rune {
			if unicode.IsControl(r) || strings.ContainsRune(`<>:"/\|?*`, r) {
				return '_'
			}
			return r
		}, stem)
		stem = strings.Trim(stem, " .")
		if stem == "" {
			stem = "scene"
		}
	}
	return fmt.Sprintf("%s_%03d.avi", stem, s.Index)
}

func checkOutputDirectory(directory string) error {
	for {
		info, err := os.Stat(directory)
		if err == nil {
			if !info.IsDir() {
				return fmt.Errorf("output path is not a directory: %s", directory)
			}
			return nil
		}
		if !os.IsNotExist(err) {
			return err
		}
		parent := filepath.Dir(directory)
		if parent == directory {
			return err
		}
		directory = parent
	}
}

// Split preflights every destination before exporting; export failures return a partial result.
func Split(ctx context.Context, source string, options SplitOptions, progress func(Progress) error) (*SplitResult, error) {
	return split(ctx, source, options, progress, false)
}

func split(ctx context.Context, source string, options SplitOptions, progress func(Progress) error, preview bool) (*SplitResult, error) {
	if options.MinDuration < 0 {
		return nil, fmt.Errorf("invalid split options")
	}
	if options.Output == "" {
		options.Output = filepath.Dir(source)
	}
	a, summary, detected, err := openScan(ctx, source, options.ScanOptions, true)
	if err != nil {
		return nil, err
	}
	defer a.Close()
	directory, err := filepath.Abs(options.Output)
	if err != nil {
		return nil, fmt.Errorf("resolve output directory: %w", err)
	}
	if err := checkOutputDirectory(directory); err != nil {
		return nil, err
	}
	intervals := scenes.MergeShort(detected, options.MinDuration, summary.Profile)
	result := SplitResult{Source: source, Output: directory,
		Format: summary.Format, Scenes: make([]SplitScene, len(intervals)), Warnings: summary.Warnings, Detected: len(detected)}
	if preview {
		result.Inspection = &summary
	}
	plans := make([]*media.OutputPlan, len(intervals))
	for i, s := range intervals {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		target := filepath.Join(directory, sceneFilename(source, s))
		if err := a.CheckDestination(target, options.Overwrite); err != nil {
			return nil, err
		}
		plan, err := a.Plan(s.StartFrame, s.EndFrame, 0)
		if err != nil {
			return nil, fmt.Errorf("plan scene %d: %w", s.Index, err)
		}
		plans[i] = plan
		status := "not_started"
		if preview {
			status = "planned"
		}
		result.Scenes[i] = SplitScene{Scene: s, OutputFile: target, Status: status}
	}
	notify := func(stage string, scene SplitScene, bytes int64) error {
		if progress == nil {
			return nil
		}
		return progress(Progress{stage, summary, len(detected), len(intervals), options.MinDuration, scene, bytes})
	}
	if err := notify("planned", SplitScene{}, 0); err != nil {
		return nil, err
	}
	var exportErr error
	if !preview {
		exportErr = ctx.Err()
		if exportErr == nil {
			if err := os.MkdirAll(directory, 0755); err != nil {
				exportErr = fmt.Errorf("create output directory: %w", err)
			}
		}
		for i, plan := range plans {
			if exportErr != nil {
				break
			}
			s := &result.Scenes[i]
			if err := ctx.Err(); err != nil {
				exportErr = err
				break
			}
			exportErr = notify("writing", *s, plan.ByteSize())
			if exportErr == nil {
				exportErr = plan.Export(ctx, s.OutputFile, options.Overwrite)
			}
			if exportErr != nil {
				s.Status = "failed"
				exportErr = fmt.Errorf("scene %d (%s): %w", s.Index, s.OutputFile, exportErr)
				break
			}
			s.Status, s.Verified = "written", true
			exportErr = notify("verified", *s, plan.ByteSize())
		}
	}
	if exportErr != nil {
		message := exportErr.Error()
		result.Error = &message
	}
	return &result, exportErr
}
