package app

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
	"unicode"
	"unicode/utf16"

	"dvsplit/internal/media"
	"dvsplit/internal/scenes"
)

// SplitOptions controls lossless exports and destination handling.
type SplitOptions struct {
	ScanOptions
	Output          string
	MinDuration     time.Duration
	Overwrite       bool
	Cut             string
	FilenamePattern *string
}

// SplitScene reports the publication state of one interval.
type SplitScene struct {
	scenes.Scene
	OutputFile string         `json:"output_file"`
	Status     string         `json:"status"`
	Verified   bool           `json:"verified"`
	Cut        *media.CutInfo `json:"cut,omitempty"`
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
}

func sceneFilename(source string, index int, extension string) string {
	base := filepath.Base(source)
	stem := strings.TrimSuffix(base, filepath.Ext(base))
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
	return fmt.Sprintf("%s_%03d%s", stem, index, extension)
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
	if options.MinDuration < 0 || (options.Cut != "" && options.Cut != "gop" && options.Cut != "strict") {
		return nil, fmt.Errorf("invalid split options")
	}
	if options.Output == "" {
		options.Output = filepath.Dir(source)
	}
	var pattern []filenamePart
	if options.FilenamePattern != nil {
		var err error
		pattern, err = parseFilenamePattern(*options.FilenamePattern)
		if err != nil {
			return nil, err
		}
	}
	a, summary, detected, err := openScan(ctx, source, options.ScanOptions)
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
	cutDetails := []media.CutInfo{}
	extension := ".avi"
	if summary.Transport != nil {
		extension = ".m2t"
		policy := options.Cut
		if policy == "" {
			policy = "gop"
		}
		if policy == "strict" && len(intervals) > 1 && summary.Transport.AUXRecognized {
			return nil, fmt.Errorf("strict camera cuts require frame-aligned AUX metadata; this Sony AUX mapping has GOP precision, use --cut gop")
		}
		aligned := make([]scenes.Scene, 0, len(intervals))
		for _, s := range intervals {
			frame, err := a.AlignFrame(s.StartFrame, policy)
			if err != nil {
				return nil, err
			}
			if frame == summary.Format.Frames || (len(aligned) > 0 && frame == aligned[len(aligned)-1].StartFrame) {
				continue
			}
			if len(aligned) > 0 {
				aligned[len(aligned)-1].EndFrame = frame
				cutDetails[len(cutDetails)-1].DetectedEnd = s.StartFrame
			}
			cutDetails = append(cutDetails, media.CutInfo{Policy: policy, DetectedStart: s.StartFrame, Adjustment: frame - s.StartFrame})
			s.StartFrame = frame
			s.Index = len(aligned) + 1
			aligned = append(aligned, s)
		}
		if _, err := a.AlignFrame(summary.Format.Frames, policy); err != nil {
			return nil, err
		}
		aligned[len(aligned)-1].EndFrame = summary.Format.Frames
		cutDetails[len(cutDetails)-1].DetectedEnd = summary.Format.Frames
		intervals = aligned
	} else if _, err := a.AlignFrame(0, options.Cut); err != nil {
		return nil, err
	}
	result := SplitResult{Source: source, Output: directory,
		Format: summary.Format, Scenes: make([]SplitScene, len(intervals)), Warnings: summary.Warnings, Detected: len(detected)}
	if preview {
		result.Inspection = &summary
	}
	plans := make([]*media.OutputPlan, len(intervals))
	if options.FilenamePattern != nil {
		names := make(map[string]int, len(intervals))
		missingDate := false
		for i, s := range intervals {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			name, original, missing, err := renderFilename(pattern, source, extension, i+1, s.Recorded)
			if err != nil {
				return nil, fmt.Errorf("scene %d filename: %w", i+1, err)
			}
			key := strings.ToUpper(name)
			if previous, found := names[key]; found {
				return nil, fmt.Errorf("duplicate output filenames for scenes %d (%q) and %d (%q)", previous+1,
					filepath.Base(result.Scenes[previous].OutputFile), i+1, name)
			}
			names[key] = i
			target := filepath.Join(directory, name)
			if runtime.GOOS == "windows" && len(utf16.Encode([]rune(target))) >= 32767 {
				return nil, fmt.Errorf("scene %d destination path is too long: %s", i+1, target)
			}
			result.Scenes[i].OutputFile = target
			if name != original+extension {
				result.Warnings = append(result.Warnings, fmt.Sprintf("scene %d filename normalized from %q to %q", i+1, original+extension, name))
			}
			missingDate = missingDate || missing
		}
		if missingDate {
			result.Warnings = append(result.Warnings, "unavailable recording date/time replaced with unknown in output filenames")
		}
		summary.Warnings = result.Warnings
	}
	for i, s := range intervals {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		target := result.Scenes[i].OutputFile
		if options.FilenamePattern == nil {
			target = filepath.Join(directory, sceneFilename(source, s.Index, extension))
		}
		if err := a.CheckDestination(target, options.Overwrite); err != nil {
			return nil, err
		}
		plan, err := a.Plan(s.StartFrame, s.EndFrame)
		if err != nil {
			return nil, fmt.Errorf("plan scene %d: %w", s.Index, err)
		}
		plans[i] = plan
		if plan.Cut != nil {
			d := cutDetails[i]
			plan.Cut.Policy = d.Policy
			plan.Cut.DetectedStart = d.DetectedStart
			plan.Cut.DetectedEnd = d.DetectedEnd
			plan.Cut.Adjustment = d.Adjustment
		}
		status := "not_started"
		if preview {
			status = "planned"
		}
		result.Scenes[i] = SplitScene{Scene: s, OutputFile: target, Status: status, Cut: plan.Cut}
	}
	notify := func(stage string, scene SplitScene) error {
		if progress == nil {
			return nil
		}
		return progress(Progress{stage, summary, len(detected), len(intervals), options.MinDuration, scene})
	}
	if err := notify("planned", SplitScene{}); err != nil {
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
			exportErr = notify("writing", *s)
			if exportErr == nil {
				exportErr = plan.Export(ctx, s.OutputFile, options.Overwrite)
			}
			if exportErr != nil {
				s.Status = "failed"
				exportErr = fmt.Errorf("scene %d (%s): %w", s.Index, s.OutputFile, exportErr)
				break
			}
			s.Status, s.Verified = "written", true
			exportErr = notify("verified", *s)
		}
	}
	if exportErr != nil {
		message := exportErr.Error()
		result.Error = &message
	}
	return &result, exportErr
}
