package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"dvsplit/internal/app"
	"dvsplit/internal/media"
)

func run(ctx context.Context, args []string, out, errOut io.Writer) error {
	const inspectUsage = "Usage: dvsplit inspect [--year-start <year>] <file.avi>\n\nInspect DV25 AVI and per-frame recording metadata.\n--year-start defaults to 1970 (years 1970-2069); allowed range: 1-9900."
	const scanUsage = "Usage: dvsplit scan [options] <file.avi>\n\n--mode auto|datecode|timecode (default auto)\n--threshold <duration>       Datecode tolerance after 1s precision allowance (default 2s)\n--year-start <year>          Recording-year window start (default 1970; range 1-9900)\n--json                       Structured JSON output\n--verbose                    Full inspection and frame boundaries in text output\nOptions may precede or follow the filename. Use -- to end options."
	const splitUsage = "Usage: dvsplit split <file.avi> --output <directory> [options]\n\n--output <directory>         Required destination directory\n--mode auto|datecode|timecode (default auto)\n--threshold <duration>       Datecode tolerance after 1s precision allowance (default 2s)\n--year-start <year>          Recording-year window start (default 1970; range 1-9900)\n--min-duration <duration>    Merge short scenes without discarding frames (default 0s)\n--dry-run                    Plan outputs without creating files or directories\n--overwrite                  Replace regular destination files after verification\n--verify                     Explicitly request SHA-256 checks (always enabled)\n--json                       Structured result on stdout, progress on stderr\n--verbose                    Detailed frame bounds and progress\nOptions may precede or follow the filename. Use -- to end options."
	const usage = "Usage: dvsplit inspect [--year-start <year>] <file.avi>\n       dvsplit scan [options] <file.avi>\n       dvsplit split <file.avi> --output <directory> [options]\n\nUse dvsplit <command> --help for options."
	if len(args) == 0 || (len(args) == 1 && (args[0] == "help" || args[0] == "--help" || args[0] == "-h")) {
		_, err := fmt.Fprintln(out, usage)
		return err
	}
	command := args[0]
	if command != "inspect" && command != "scan" && command != "split" {
		return fmt.Errorf("unknown or unavailable command %q; use dvsplit --help", args[0])
	}
	if len(args) == 2 && (args[1] == "--help" || args[1] == "-h") {
		help := inspectUsage
		if command == "scan" {
			help = scanUsage
		} else if command == "split" {
			help = splitUsage
		}
		_, err := fmt.Fprintln(out, help)
		return err
	}
	yearStart, path, options := 1970, "", true
	scan := app.ScanOptions{Mode: "auto", Threshold: 2 * time.Second}
	split := app.SplitOptions{}
	jsonOutput, verbose := false, false
	seen := make(map[string]bool)
	for i := 1; i < len(args); i++ {
		arg := args[i]
		if options && arg == "--" {
			options = false
			continue
		}
		if options && strings.HasPrefix(arg, "--") {
			name, value, hasValue := strings.Cut(arg, "=")
			allowed := name == "--year-start" || (command != "inspect" && (name == "--mode" || name == "--threshold" || name == "--json" || name == "--verbose")) ||
				(command == "split" && (name == "--output" || name == "--min-duration" || name == "--dry-run" || name == "--overwrite" || name == "--verify"))
			if !allowed {
				return fmt.Errorf("unknown %s option %q", command, arg)
			}
			if seen[name] {
				return fmt.Errorf("%s specified more than once", name)
			}
			seen[name] = true
			if name == "--json" || name == "--verbose" || name == "--dry-run" || name == "--overwrite" || name == "--verify" {
				if hasValue {
					return fmt.Errorf("%s does not accept a value", name)
				}
				switch name {
				case "--json":
					jsonOutput = true
				case "--verbose":
					verbose = true
				case "--dry-run":
					split.DryRun = true
				case "--overwrite":
					split.Overwrite = true
				case "--verify":
					// Verification is mandatory, including when this flag is absent.
				}
				continue
			}
			if !hasValue {
				i++
				if i == len(args) || strings.HasPrefix(args[i], "--") {
					return fmt.Errorf("%s requires a value", name)
				}
				value = args[i]
			}
			switch name {
			case "--year-start":
				var err error
				yearStart, err = strconv.Atoi(value)
				if err != nil || yearStart < 1 || yearStart > 9900 {
					return fmt.Errorf("invalid --year-start %q: expected an integer from 1 to 9900", value)
				}
			case "--mode":
				if value != "auto" && value != "datecode" && value != "timecode" {
					return fmt.Errorf("invalid --mode %q: expected auto, datecode, or timecode", value)
				}
				scan.Mode = value
			case "--threshold":
				var err error
				scan.Threshold, err = time.ParseDuration(value)
				if err != nil || scan.Threshold < 0 {
					return fmt.Errorf("invalid --threshold %q: expected a nonnegative duration", value)
				}
			case "--output":
				if strings.TrimSpace(value) == "" {
					return fmt.Errorf("--output requires a directory")
				}
				split.Output = value
			case "--min-duration":
				var err error
				split.MinDuration, err = time.ParseDuration(value)
				if err != nil || split.MinDuration < 0 {
					return fmt.Errorf("invalid --min-duration %q: expected a nonnegative duration", value)
				}
			}
			continue
		}
		if arg == "" || path != "" {
			return fmt.Errorf("expected one source file: dvsplit %s [options] <file.avi>", command)
		}
		path = arg
	}
	if path == "" {
		return fmt.Errorf("expected one source file: dvsplit %s [options] <file.avi>", command)
	}
	if command == "split" && split.Output == "" {
		return fmt.Errorf("split requires --output <directory>")
	}
	scan.YearStart = yearStart
	switch command {
	case "inspect":
		summary, err := app.Inspect(ctx, path, yearStart)
		if err != nil {
			return err
		}
		return writeInspection(out, summary)
	case "scan":
		result, err := app.Scan(ctx, path, scan)
		if err != nil {
			return err
		}
		return writeScan(ctx, out, result, scan, jsonOutput, verbose)
	default:
		split.ScanOptions = scan
		result, err := app.Split(ctx, path, split, func(p app.Progress) error {
			switch p.Stage {
			case "planned":
				if verbose {
					if err := writeInspection(errOut, p.Inspection); err != nil {
						return err
					}
					_, err := fmt.Fprintf(errOut, "Detected %d scenes; %d output intervals after minimum duration %s. SHA-256 verification is always enabled.\n", p.Detected, p.Total, p.MinDuration)
					return err
				}
				for _, warning := range p.Inspection.Warnings {
					if _, err := fmt.Fprintln(errOut, "Warning:", warning); err != nil {
						return err
					}
				}
			case "writing":
				if _, err := fmt.Fprintf(errOut, "Writing scene %d/%d: %s\n", p.Scene.Index, p.Total, p.Scene.OutputFile); err != nil {
					return err
				}
				if verbose {
					_, err := fmt.Fprintf(errOut, "  Frames [%d, %d), %d planned bytes\n", p.Scene.StartFrame, p.Scene.EndFrame, p.Bytes)
					return err
				}
			case "verified":
				if verbose {
					_, err := fmt.Fprintln(errOut, "  Written and verified")
					return err
				}
			}
			return nil
		})
		if result == nil {
			return err
		}
		profile := media.Profile{Rate: result.Format.FPSNum, Scale: result.Format.FPSDen}
		return errors.Join(err, writeSplitResult(out, *result, profile, jsonOutput, verbose))
	}
}

func writeInspection(out io.Writer, a media.Summary) error {
	f := a.Format
	audio := "None (embedded in DV)"
	if len(a.AudioStreams) != 0 {
		ids := make([]string, 0, len(a.AudioStreams))
		for _, id := range a.AudioStreams {
			ids = append(ids, fmt.Sprintf("%02d", id))
		}
		audio = strings.Join(ids, ", ")
	}
	_, err := fmt.Fprintf(out, "File: %s\nContainer: %s\nVideo Stream: %02d\nFourCC: %s\nAVI Type: Type-%d\nAudio Streams: %s\nSystem: %s\nResolution: %dx%d\nFrame Rate: %d/%d\nTimebase: %d/%d\nVideo Frames: %d\nDV Frame Size: %d\nAVI Index: %s\nRecording Year Window: %d-%d\n",
		a.Source, f.Container, a.VideoStream, f.Codec, f.DVType, audio,
		a.Profile.System, a.Profile.Width, a.Profile.Height, a.Profile.Rate, a.Profile.Scale,
		a.Profile.Scale, a.Profile.Rate, f.Frames, a.Profile.FrameSize, a.IndexDescription, a.YearStart, a.YearStart+99)
	if err != nil {
		return err
	}
	for field, name := range []string{"Recording Date", "Recording Time", "SMPTE Timecode"} {
		s := a.Metadata[field]
		first := "unavailable"
		if s.Valid != 0 {
			first = fmt.Sprintf("%s (frame %d)", s.First.Text(field), s.FirstFrame)
		}
		if _, err := fmt.Fprintf(out, "%s: %d/%d valid frames; first: %s\n  Missing: %s; Invalid: %s; Conflicting: %s; Audio fallback: %s\n",
			name, s.Valid, f.Frames, first, formatCount(s.Missing), formatCount(s.Invalid), formatCount(s.Conflict), formatCount(s.AudioFallback)); err != nil {
			return err
		}
		if field != media.TimecodeField {
			if _, err := fmt.Fprintf(out, "  Subcode disagreement: %s; Subcode fallback: %s\n", formatCount(s.SubcodeDisagreement), formatCount(s.SubcodeFallback)); err != nil {
				return err
			}
		}
	}
	for _, warning := range a.Warnings {
		if _, err := fmt.Fprintln(out, "Warning:", warning); err != nil {
			return err
		}
	}
	return nil
}

func formatCount(c media.Count) string {
	if c.Count == 0 {
		return "0"
	}
	return fmt.Sprintf("%d (first frame %d)", c.Count, c.First)
}

func writeScan(ctx context.Context, out io.Writer, result app.ScanResult, options app.ScanOptions, jsonOutput, verbose bool) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	a, f, p := result.Inspection, result.Format, result.Inspection.Profile
	if jsonOutput {
		encoder := json.NewEncoder(out)
		encoder.SetIndent("", "  ")
		return encoder.Encode(result)
	}
	if verbose {
		if err := writeInspection(out, a); err != nil {
			return err
		}
	} else {
		if _, err := fmt.Fprintf(out, "File: %s\nContainer: %s\nDV Type: Type-%d\nCodec: %s\nSystem: %s\nResolution: %dx%d\nFrame Rate: %d/%d\nFrames: %d\nRecording Date: %d/%d valid frames\nRecording Time: %d/%d valid frames\nSMPTE Timecode: %d/%d valid frames\n",
			result.Source, f.Container, f.DVType, f.Codec, p.System, p.Width, p.Height, p.Rate, p.Scale, f.Frames,
			a.Metadata[media.RecordingDate].Valid, f.Frames, a.Metadata[media.RecordingTime].Valid, f.Frames, a.Metadata[media.TimecodeField].Valid, f.Frames); err != nil {
			return err
		}
	}
	if _, err := fmt.Fprintf(out, "Duration: %s\nMode: %s\nDatecode Threshold: %s (+1s precision allowance)\n\nScenes: %d\n\n",
		frameDuration(f.Frames, p), options.Mode, options.Threshold, len(result.Scenes)); err != nil {
		return err
	}
	table := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
	header := "#\tRecording Start\tDuration\tFrames"
	if verbose {
		header += "\tStart Frame\tEnd Frame (exclusive)\tStart Timecode\tReason"
	}
	if _, err := fmt.Fprintln(table, header); err != nil {
		return err
	}
	for _, s := range result.Scenes {
		if err := ctx.Err(); err != nil {
			return err
		}
		recorded, tc := "-", "-"
		if s.Recorded != nil {
			recorded = strings.Replace(*s.Recorded, "T", " ", 1)
		}
		if s.StartTimecode != nil {
			tc = *s.StartTimecode
		}
		row := fmt.Sprintf("%03d\t%s\t%s\t%d", s.Index, recorded, frameDuration(s.EndFrame-s.StartFrame, p), s.EndFrame-s.StartFrame)
		if verbose {
			row += fmt.Sprintf("\t%d\t%d\t%s\t%s", s.StartFrame, s.EndFrame, tc, s.Reason)
		}
		if _, err := fmt.Fprintln(table, row); err != nil {
			return err
		}
	}
	if err := table.Flush(); err != nil {
		return err
	}
	if !verbose {
		for _, warning := range a.Warnings {
			if _, err := fmt.Fprintln(out, "Warning:", warning); err != nil {
				return err
			}
		}
	}
	return nil
}

func frameDuration(frames int64, p media.Profile) string {
	ticks, rate := frames*int64(p.Scale), int64(p.Rate)
	seconds := ticks / rate
	milliseconds := ((ticks%rate)*1000 + rate/2) / rate
	if milliseconds == 1000 {
		seconds++
		milliseconds = 0
	}
	return fmt.Sprintf("%02d:%02d:%02d.%03d", seconds/3600, seconds/60%60, seconds%60, milliseconds)
}

func writeSplitResult(out io.Writer, result app.SplitResult, profile media.Profile, jsonOutput, verbose bool) error {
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
		result.Source, result.Output, result.Detected, len(result.Scenes), written, result.Format.Frames, result.DryRun); err != nil {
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
