package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"text/tabwriter"
	"time"

	"dvsplit/internal/app"
	"dvsplit/internal/media"
)

func run(ctx context.Context, args []string, out, errOut io.Writer) error {
	const optionsUsage = `

--output <directory>         Destination (default source directory)
--pattern <pattern>          Output filename stem (default <name>_000)
--mode auto|datecode|timecode Detection mode (default auto)
--threshold <duration>       Datecode tolerance after 1s allowance (default 2s)
--min-duration <duration>    Merge short scenes without discarding frames (default 1s)
--overwrite                  Permit replacement of regular destination files
--cut gop|strict              HDV cut policy (default gop; HDV only)
--json                       Structured output on stdout
--verbose                    Detailed inspection, frame bounds, and progress
Options may precede or follow the filename. Use -- to end options.`
	const scanUsage = "Usage: dvsplit scan [options] <file>\n\nInspect DV AVI or HDV MPEG-TS and preview exports without creating files.\nContent determines the format; file extensions are hints." + optionsUsage
	const splitUsage = "Usage: dvsplit split [options] <file>\n\nExport DV AVI or HDV MPEG-TS scenes without re-encoding; SHA-256 verification is always enabled." + optionsUsage
	const usage = "Usage: dvsplit scan [options] <file>\n       dvsplit split [options] <file>\n\nSupports DV AVI and HDV MPEG-TS. Content determines format; extensions are hints.\nUse dvsplit <command> --help for options."
	if len(args) == 0 || (len(args) == 1 && (args[0] == "help" || args[0] == "--help" || args[0] == "-h")) {
		_, err := fmt.Fprintln(out, usage)
		return err
	}
	command := args[0]
	if command != "scan" && command != "split" {
		return fmt.Errorf("unknown or unavailable command %q; use dvsplit --help", command)
	}
	if len(args) == 2 && (args[1] == "--help" || args[1] == "-h") {
		help := scanUsage
		if command == "split" {
			help = splitUsage
		}
		_, err := fmt.Fprintln(out, help)
		return err
	}
	path, options := "", true
	split := app.SplitOptions{
		ScanOptions: app.ScanOptions{Mode: "auto", Threshold: 2 * time.Second},
		MinDuration: time.Second,
	}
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
			allowed := name == "--mode" || name == "--threshold" || name == "--json" || name == "--verbose" ||
				name == "--output" || name == "--pattern" || name == "--min-duration" || name == "--overwrite" || name == "--cut"
			if !allowed {
				return fmt.Errorf("unknown %s option %q", command, arg)
			}
			if seen[name] {
				return fmt.Errorf("%s specified more than once", name)
			}
			seen[name] = true
			if name == "--json" || name == "--verbose" || name == "--overwrite" {
				if hasValue {
					return fmt.Errorf("%s does not accept a value", name)
				}
				switch name {
				case "--json":
					jsonOutput = true
				case "--verbose":
					verbose = true
				case "--overwrite":
					split.Overwrite = true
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
			case "--cut":
				if value != "gop" && value != "strict" {
					return fmt.Errorf("invalid --cut %q: expected gop or strict", value)
				}
				split.Cut = value
			case "--mode":
				if value != "auto" && value != "datecode" && value != "timecode" {
					return fmt.Errorf("invalid --mode %q: expected auto, datecode, or timecode", value)
				}
				split.Mode = value
			case "--threshold":
				var err error
				split.Threshold, err = time.ParseDuration(value)
				if err != nil || split.Threshold < 0 {
					return fmt.Errorf("invalid --threshold %q: expected a nonnegative duration", value)
				}
			case "--output":
				if strings.TrimSpace(value) == "" {
					return fmt.Errorf("--output requires a directory")
				}
				split.Output = value
			case "--pattern":
				split.FilenamePattern = &value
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
			return fmt.Errorf("expected one source file: dvsplit %s [options] <file>", command)
		}
		path = arg
	}
	if path == "" {
		return fmt.Errorf("expected one source file: dvsplit %s [options] <file>", command)
	}
	if command == "scan" {
		result, err := app.Scan(ctx, path, split)
		if err != nil {
			return err
		}
		return writeScan(ctx, out, *result, split, jsonOutput, verbose)
	}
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
				_, err := fmt.Fprintf(errOut, "  Frames [%d, %d)\n", p.Scene.StartFrame, p.Scene.EndFrame)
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

func writeInspection(out io.Writer, a media.Summary) error {
	f := a.Format
	var err error
	if a.Transport != nil {
		t := a.Transport
		_, err = fmt.Fprintf(out, "File: %s\nContainer: MPEG-TS (%d-byte packets)\nCodec: %s\nProgram: %d\nPCR PID: 0x%04x\nVideo PID: 0x%04x\nResolution: %dx%d\nFrame Rate: %d/%d\nVideo Frames: %d\nAUX recognized: %t\nMetadata mapping: %s\n", a.Source, t.PacketSize, f.Codec, t.ProgramNumber, t.PCRPID, t.VideoPID, f.Width, f.Height, f.FPSNum, f.FPSDen, f.Frames, t.AUXRecognized, t.MetadataMapping)
		if err != nil {
			return err
		}
		for _, stream := range t.Streams {
			if _, err = fmt.Fprintf(out, "  PID 0x%04x: %s (type 0x%02x)\n", stream.PID, stream.Codec, stream.Type); err != nil {
				return err
			}
		}
	} else {
		audio := "None (embedded in DV)"
		if len(a.AudioStreams) != 0 {
			ids := make([]string, 0, len(a.AudioStreams))
			for _, id := range a.AudioStreams {
				ids = append(ids, fmt.Sprintf("%02d", id))
			}
			audio = strings.Join(ids, ", ")
		}
		_, err = fmt.Fprintf(out, "File: %s\nContainer: %s\nVideo Stream: %02d\nFourCC: %s\nAVI Type: Type-%d\nAudio Streams: %s\nSystem: %s\nResolution: %dx%d\nFrame Rate: %d/%d\nTimebase: %d/%d\nVideo Frames: %d\nDV Frame Size: %d\nAVI Index: %s\nRecording Year Window: %d-%d\n",
			a.Source, f.Container, a.VideoStream, f.Codec, f.DVType, audio,
			a.Profile.System, a.Profile.Width, a.Profile.Height, a.Profile.Rate, a.Profile.Scale,
			a.Profile.Scale, a.Profile.Rate, f.Frames, a.Profile.FrameSize, a.IndexDescription, a.YearStart, a.YearStart+99)
	}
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
		if field != media.TimecodeField && a.Transport == nil {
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

func writeScan(ctx context.Context, out io.Writer, result app.SplitResult, options app.SplitOptions, jsonOutput, verbose bool) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if jsonOutput {
		encoder := json.NewEncoder(out)
		encoder.SetIndent("", "  ")
		return encoder.Encode(result)
	}
	a, f := result.Inspection, result.Format
	if verbose || a.Transport != nil {
		if err := writeInspection(out, *a); err != nil {
			return err
		}
	} else {
		if _, err := fmt.Fprintf(out, "Container: %s\nDV Type: Type-%d\nCodec: %s\nSystem: %s\nResolution: %dx%d\nFrame Rate: %d/%d\nRecording Date: %d/%d valid frames\nRecording Time: %d/%d valid frames\nSMPTE Timecode: %d/%d valid frames\n",
			f.Container, f.DVType, f.Codec, f.System, f.Width, f.Height, f.FPSNum, f.FPSDen,
			a.Metadata[media.RecordingDate].Valid, f.Frames, a.Metadata[media.RecordingTime].Valid, f.Frames, a.Metadata[media.TimecodeField].Valid, f.Frames); err != nil {
			return err
		}
		for _, warning := range result.Warnings {
			if _, err := fmt.Fprintln(out, "Warning:", warning); err != nil {
				return err
			}
		}
	}
	if _, err := fmt.Fprintf(out, "Duration: %s\nMode: %s\nDatecode Threshold: %s (+1s precision allowance)\nMinimum Duration: %s\nPreview: no files or directories created\n",
		frameDuration(f.Frames, a.Profile), options.Mode, options.Threshold, options.MinDuration); err != nil {
		return err
	}
	return writeSplitResult(out, result, a.Profile, false, verbose)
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
	if _, err := fmt.Fprintf(out, "Source: %s\nOutput: %s\nDetected Scenes: %d\nOutput Scenes: %d\nWritten and Verified: %d\nFrames: %d\n\n",
		result.Source, result.Output, result.Detected, len(result.Scenes), written, result.Format.Frames); err != nil {
		return err
	}
	table := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
	header := "#\tFile\tRecording Start\tStart Frame\tEnd Frame (exclusive)\tFrames\tDuration\tStatus\tVerified"
	if verbose {
		header += "\tStart Timecode\tReason"
	}
	if _, err := fmt.Fprintln(table, header); err != nil {
		return err
	}
	for _, s := range result.Scenes {
		recorded, tc := "-", "-"
		if s.Recorded != nil {
			recorded = strings.Replace(*s.Recorded, "T", " ", 1)
		}
		if s.StartTimecode != nil {
			tc = *s.StartTimecode
		}
		row := fmt.Sprintf("%03d\t%s\t%s\t%d\t%d\t%d\t%s\t%s\t%t", s.Index, filepath.Base(s.OutputFile), recorded, s.StartFrame, s.EndFrame,
			s.EndFrame-s.StartFrame, frameDuration(s.EndFrame-s.StartFrame, profile), s.Status, s.Verified)
		if verbose {
			row += "\t" + tc + "\t" + s.Reason
			if s.Cut != nil {
				row += fmt.Sprintf("; %s cut, detected [%d,%d), start adjustment %+d frames, audio adjustment %v (90 kHz ticks)", s.Cut.Policy, s.Cut.DetectedStart, s.Cut.DetectedEnd, s.Cut.Adjustment, s.Cut.AudioAdjustment)
			}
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
