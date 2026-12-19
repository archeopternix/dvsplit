package app

import (
	"context"
	"fmt"
	"log/slog"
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
	Output      string
	MinDuration time.Duration
	Overwrite   bool
	Cut         string
	// FilenamePattern is the output stem pattern. Nil keeps the CLI's default naming.
	FilenamePattern *string
	Naming          *Naming
	Logger          *slog.Logger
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
	// PreflightIssues contains per-destination and per-scene problems found by Simulate.
	PreflightIssues []error `json:"-"`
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

func destinationPathTooLong(path string) bool {
	return runtime.GOOS == "windows" && len(utf16.Encode([]rune(path))) >= 32767
}

// Split preflights every destination before exporting. Export failures return a partial result.
func Split(ctx context.Context, source string, options SplitOptions, progress func(Progress) error) (*SplitResult, error) {
	return split(ctx, source, options, progress, exportOperation)
}

type operation uint8

const (
	scanOperation operation = iota
	simulationOperation
	exportOperation
)

func split(ctx context.Context, source string, options SplitOptions, progress func(Progress) error, mode operation) (*SplitResult, error) {
	preview := mode != exportOperation
	collectIssues := mode == simulationOperation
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
	logger := options.Logger
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	logger.Info("Scanning source metadata")
	a, summary, detected, err := openScan(ctx, source, options.ScanOptions)
	if err != nil {
		return nil, err
	}
	defer a.Close()
	logger.Info("Source scanned", "container", summary.Format.Container, "codec", summary.Format.Codec,
		"frames", summary.Format.Frames, "fps_num", summary.Format.FPSNum, "fps_den", summary.Format.FPSDen,
		"detected_scenes", len(detected))
	for _, warning := range summary.Warnings {
		logger.Warn(warning)
	}
	directory, err := filepath.Abs(options.Output)
	if err != nil {
		return nil, fmt.Errorf("resolve output directory: %w", err)
	}
	directoryErr := checkOutputDirectory(directory)
	if directoryErr != nil && !collectIssues {
		return nil, directoryErr
	}
	intervals := scenes.MergeShort(detected, options.MinDuration, summary.Profile)
	cutDetails := []media.CutInfo{}
	extension := ".avi"
	if summary.Transport != nil {
		logger.Info("HDV metadata mapping", "mapping", summary.Transport.MetadataMapping)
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
	preflightIssue := func(issue error) {
		result.PreflightIssues = append(result.PreflightIssues, issue)
		logger.Error("Preflight issue", "error", issue)
	}
	if directoryErr != nil {
		preflightIssue(directoryErr)
	}
	var plans []*media.OutputPlan
	if !preview {
		plans = make([]*media.OutputPlan, len(intervals))
	}
	logger.Info("Preflighting output filenames", "export_scenes", len(intervals))
	if options.FilenamePattern != nil || options.Naming != nil {
		names := make(map[string]int, len(intervals))
		missingDate := false
		for i, s := range intervals {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			var name, original string
			var missing bool
			var err error
			if options.Naming != nil {
				name, original, missing, err = options.Naming.render(source, extension, i, s.StartFrame, s.Recorded)
			} else {
				name, original, missing, err = renderFilename(pattern, source, extension, i+1, s.Recorded)
			}
			if err != nil {
				issue := fmt.Errorf("scene %d filename: %w", i+1, err)
				if !collectIssues {
					return nil, issue
				}
				preflightIssue(issue)
				continue
			}
			if name != original+extension {
				warning := fmt.Sprintf("scene %d filename normalized from %q to %q", i+1, original+extension, name)
				result.Warnings = append(result.Warnings, warning)
				logger.Warn(warning)
			}
			if missing && !missingDate {
				missingDate = true
				const warning = "unavailable recording date/time replaced with unknown in output filenames"
				result.Warnings = append(result.Warnings, warning)
				logger.Warn(warning)
			}
			key := strings.ToUpper(name)
			if previous, found := names[key]; found {
				issue := fmt.Errorf("duplicate output filenames for scenes %d (%q) and %d (%q)", previous+1,
					filepath.Base(result.Scenes[previous].OutputFile), i+1, name)
				if !collectIssues {
					return nil, issue
				}
				preflightIssue(issue)
				result.Scenes[previous].Status = "blocked"
				result.Scenes[i].Status = "blocked"
			} else {
				names[key] = i
			}
			target := filepath.Join(directory, name)
			result.Scenes[i].OutputFile = target
			if destinationPathTooLong(target) {
				issue := fmt.Errorf("scene %d destination path is too long: %s", i+1, target)
				if !collectIssues {
					return nil, issue
				}
				preflightIssue(issue)
				result.Scenes[i].Status = "blocked"
			}
		}
		summary.Warnings = result.Warnings
	}
	for i, s := range intervals {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		scene := &result.Scenes[i]
		scene.Scene = s
		target := scene.OutputFile
		if options.FilenamePattern == nil && options.Naming == nil {
			target = filepath.Join(directory, sceneFilename(source, s.Index, extension))
		} else if target == "" {
			scene.Status = "blocked"
			continue
		}
		scene.OutputFile = target
		if logger.Enabled(ctx, slog.LevelInfo) {
			attrs := []any{"scene", s.Index, "start_frame", s.StartFrame, "end_frame_exclusive", s.EndFrame, "file", target}
			if s.Recorded != nil {
				attrs = append(attrs, "recorded", *s.Recorded, "timestamp_precision", "second")
			}
			if s.StartTimecode != nil {
				attrs = append(attrs, "start_timecode", *s.StartTimecode)
			}
			logger.Info("Planned scene", attrs...)
		}
		if directoryErr != nil {
			scene.Status = "blocked"
		} else if scene.Status != "blocked" || !destinationPathTooLong(target) {
			if err := a.CheckDestination(target, options.Overwrite); err != nil {
				if !collectIssues {
					return nil, err
				}
				preflightIssue(fmt.Errorf("scene %d destination: %w", s.Index, err))
				scene.Status = "blocked"
			}
		}
		plan, err := a.Plan(s.StartFrame, s.EndFrame)
		if err != nil {
			issue := fmt.Errorf("plan scene %d: %w", s.Index, err)
			if !collectIssues || ctx.Err() != nil {
				return nil, issue
			}
			preflightIssue(issue)
			scene.Status = "blocked"
			continue
		}
		if !preview {
			plans[i] = plan
		}
		if plan.Cut != nil {
			d := cutDetails[i]
			plan.Cut.Policy = d.Policy
			plan.Cut.DetectedStart = d.DetectedStart
			plan.Cut.DetectedEnd = d.DetectedEnd
			plan.Cut.Adjustment = d.Adjustment
			if logger.Enabled(ctx, slog.LevelInfo) {
				logger.Info("HDV cut", "scene", s.Index, "policy", d.Policy, "adjustment_frames", d.Adjustment,
					"detected_start", d.DetectedStart, "detected_end_exclusive", d.DetectedEnd,
					"independent", plan.Cut.Independent, "audio_adjustment_90k", plan.Cut.AudioAdjustment)
			}
		}
		scene.Cut = plan.Cut
		if scene.Status != "blocked" {
			scene.Status = "not_started"
			if preview {
				scene.Status = "planned"
			}
		}
	}
	if collectIssues && len(result.PreflightIssues) > 0 {
		return &result, nil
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
				logger.Info("Writing scene", "scene", s.Index, "file", s.OutputFile)
				exportErr = plan.Export(ctx, s.OutputFile, options.Overwrite)
			}
			if exportErr != nil {
				s.Status = "failed"
				exportErr = fmt.Errorf("scene %d (%s): %w", s.Index, s.OutputFile, exportErr)
				break
			}
			s.Status, s.Verified = "written", true
			logger.Info("Scene written and verified", "scene", s.Index, "file", s.OutputFile)
			exportErr = notify("verified", *s)
		}
	}
	if exportErr != nil {
		message := exportErr.Error()
		result.Error = &message
	}
	return &result, exportErr
}
