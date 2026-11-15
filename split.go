package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"text/tabwriter"
	"time"
	"unicode"
)

type splitOptions struct {
	output            string
	minDuration       time.Duration
	dryRun, overwrite bool
}

type splitScene struct {
	scene
	OutputFile string `json:"output_file"`
	Status     string `json:"status"`
	Verified   bool   `json:"verified"`
}

type splitResult struct {
	Source   string       `json:"source"`
	Output   string       `json:"output"`
	DryRun   bool         `json:"dry_run"`
	Format   scanFormat   `json:"format"`
	Scenes   []splitScene `json:"scenes"`
	Warnings []string     `json:"warnings"`
	Error    *string      `json:"error"`
	detected int
}

func mergeShortScenes(scenes []scene, minimum time.Duration, profile dvProfile) []scene {
	short := func(s scene) bool {
		ticks, rate := (s.EndFrame-s.StartFrame)*int64(profile.scale), int64(profile.rate)
		seconds := int64(minimum / time.Second)
		return ticks/rate < seconds || (ticks/rate == seconds && (ticks%rate)*int64(time.Second) < int64(minimum%time.Second)*rate)
	}
	merged := make([]scene, 0, len(scenes))
	for _, s := range scenes {
		if len(merged) != 0 && ((len(merged) == 1 && short(merged[0])) || short(s)) {
			merged[len(merged)-1].EndFrame = s.EndFrame
			continue
		}
		s.Index = len(merged) + 1
		merged = append(merged, s)
	}
	return merged
}

func sceneFilename(source string, s scene) string {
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

func splitAVI(ctx context.Context, a *aviReader, source string, options splitOptions, jsonOutput, verbose bool, out, errOut io.Writer) error {
	directory, err := filepath.Abs(options.output)
	if err != nil {
		return fmt.Errorf("resolve output directory: %w", err)
	}
	if err := checkOutputDirectory(directory); err != nil {
		return err
	}
	detected := a.streams[a.video].detector.scenes
	scenes := mergeShortScenes(detected, options.minDuration, a.profile)
	container := "AVI"
	if a.openDML {
		container = "OpenDML AVI"
	}
	p := a.profile
	result := splitResult{Source: source, Output: directory, DryRun: options.dryRun,
		Format: scanFormat{container, strings.ToLower(a.streams[a.video].handler), a.dvType, p.system, p.width, p.height, p.rate, p.scale, a.streams[a.video].packets},
		Scenes: make([]splitScene, len(scenes)), Warnings: append([]string{}, a.warnings...), detected: len(detected)}
	plans := make([]*aviOutputPlan, len(scenes))
	for i, s := range scenes {
		if err := ctx.Err(); err != nil {
			return err
		}
		target := filepath.Join(directory, sceneFilename(source, s))
		if err := checkDestination(target, a.info, options.overwrite); err != nil {
			return err
		}
		plan, err := planAVI(a, s.StartFrame, s.EndFrame, 0)
		if err != nil {
			return fmt.Errorf("plan scene %d: %w", s.Index, err)
		}
		plans[i] = plan
		status := "not_started"
		if options.dryRun {
			status = "planned"
		}
		result.Scenes[i] = splitScene{scene: s, OutputFile: target, Status: status}
	}
	if verbose {
		if err := writeInspection(errOut, a, source, a.yearStart); err != nil {
			return err
		}
		if _, err := fmt.Fprintf(errOut, "Detected %d scenes; %d output intervals after minimum duration %s. SHA-256 verification is always enabled.\n", len(detected), len(scenes), options.minDuration); err != nil {
			return err
		}
	} else {
		for _, warning := range a.warnings {
			if _, err := fmt.Fprintln(errOut, "Warning:", warning); err != nil {
				return err
			}
		}
	}
	var exportErr error
	if !options.dryRun {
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
			_, exportErr = fmt.Fprintf(errOut, "Writing scene %d/%d: %s\n", i+1, len(plans), s.OutputFile)
			if exportErr == nil && verbose {
				_, exportErr = fmt.Fprintf(errOut, "  Frames [%d, %d), %d planned bytes\n", s.StartFrame, s.EndFrame, plan.size)
			}
			if exportErr == nil {
				exportErr = plan.export(ctx, s.OutputFile, options.overwrite)
			}
			if exportErr != nil {
				s.Status = "failed"
				exportErr = fmt.Errorf("scene %d (%s): %w", s.Index, s.OutputFile, exportErr)
				break
			}
			s.Status, s.Verified = "written", true
			if verbose {
				_, exportErr = fmt.Fprintln(errOut, "  Written and verified")
			}
		}
	}
	if exportErr != nil {
		message := exportErr.Error()
		result.Error = &message
	}
	return errors.Join(exportErr, writeSplitResult(out, result, a.profile, jsonOutput, verbose))
}

func writeSplitResult(out io.Writer, result splitResult, profile dvProfile, jsonOutput, verbose bool) error {
	if jsonOutput {
		encoder := json.NewEncoder(out)
		encoder.SetIndent("", "  ")
		return encoder.Encode(result)
	}
	written := 0
	for _, s := range result.Scenes {
		if s.Status == "written" {
			written++
		}
	}
	if _, err := fmt.Fprintf(out, "Source: %s\nOutput: %s\nDetected Scenes: %d\nOutput Scenes: %d\nWritten and Verified: %d\nFrames: %d\nDry Run: %t\n\n",
		result.Source, result.Output, result.detected, len(result.Scenes), written, result.Format.Frames, result.DryRun); err != nil {
		return err
	}
	table := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
	header := "#\tFile\tStart Frame\tEnd Frame (exclusive)\tFrames\tDuration\tStatus\tVerified"
	if verbose {
		header += "\tReason"
	}
	if _, err := fmt.Fprintln(table, header); err != nil {
		return err
	}
	for _, s := range result.Scenes {
		row := fmt.Sprintf("%03d\t%s\t%d\t%d\t%d\t%s\t%s\t%t", s.Index, filepath.Base(s.OutputFile), s.StartFrame, s.EndFrame,
			s.EndFrame-s.StartFrame, frameDuration(s.EndFrame-s.StartFrame, profile), s.Status, s.Verified)
		if verbose {
			row += "\t" + s.Reason
		}
		if _, err := fmt.Fprintln(table, row); err != nil {
			return err
		}
	}
	if err := table.Flush(); err != nil {
		return err
	}
	if result.Error != nil {
		_, err := fmt.Fprintln(out, "Error:", *result.Error)
		return err
	}
	return nil
}
