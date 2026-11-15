package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"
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
	scan := scanOptions{mode: "auto", threshold: 2 * time.Second}
	split := splitOptions{}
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
					split.dryRun = true
				case "--overwrite":
					split.overwrite = true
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
				scan.mode = value
			case "--threshold":
				var err error
				scan.threshold, err = time.ParseDuration(value)
				if err != nil || scan.threshold < 0 {
					return fmt.Errorf("invalid --threshold %q: expected a nonnegative duration", value)
				}
			case "--output":
				if strings.TrimSpace(value) == "" {
					return fmt.Errorf("--output requires a directory")
				}
				split.output = value
			case "--min-duration":
				var err error
				split.minDuration, err = time.ParseDuration(value)
				if err != nil || split.minDuration < 0 {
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
	if command == "split" && split.output == "" {
		return fmt.Errorf("split requires --output <directory>")
	}
	var scanConfig *scanOptions
	if command != "inspect" {
		scanConfig = &scan
	}
	f, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("open source: %w", err)
	}
	defer f.Close()
	a, err := readAVI(ctx, f, yearStart, scanConfig, command == "split")
	if err != nil {
		return err
	}
	if command == "scan" {
		return writeScan(ctx, out, a, path, yearStart, jsonOutput, verbose)
	}
	if command == "split" {
		return splitAVI(ctx, a, path, split, jsonOutput, verbose, out, errOut)
	}
	return writeInspection(out, a, path, yearStart)
}

func writeInspection(out io.Writer, a *aviReader, path string, yearStart int) error {
	v := a.streams[a.video]
	container := "AVI"
	if a.openDML {
		container = "OpenDML AVI"
	}
	audio := "None (embedded in DV)"
	if len(a.audio) != 0 {
		ids := make([]string, 0, len(a.audio))
		for _, id := range a.audio {
			ids = append(ids, fmt.Sprintf("%02d", id))
		}
		audio = strings.Join(ids, ", ")
	}
	_, err := fmt.Fprintf(out, "File: %s\nContainer: %s\nVideo Stream: %02d\nFourCC: %s\nAVI Type: Type-%d\nAudio Streams: %s\nSystem: %s\nResolution: %dx%d\nFrame Rate: %d/%d\nTimebase: %d/%d\nVideo Frames: %d\nDV Frame Size: %d\nAVI Index: %s\nRecording Year Window: %d-%d\n",
		path, container, a.video, strings.ToLower(v.handler), a.dvType, audio,
		a.profile.system, a.profile.width, a.profile.height, a.profile.rate, a.profile.scale,
		a.profile.scale, a.profile.rate, v.packets, a.profile.frameSize, a.indexDescription, yearStart, yearStart+99)
	if err != nil {
		return err
	}
	for field, name := range []string{"Recording Date", "Recording Time", "SMPTE Timecode"} {
		s := v.metadata[field]
		first := "unavailable"
		if s.valid != 0 {
			first = fmt.Sprintf("%s (frame %d)", s.first.text(field), s.firstFrame)
		}
		if _, err := fmt.Fprintf(out, "%s: %d/%d valid frames; first: %s\n  Missing: %s; Invalid: %s; Conflicting: %s; Audio fallback: %s\n",
			name, s.valid, v.packets, first, s.missing.text(), s.invalid.text(), s.conflict.text(), s.audioFallback.text()); err != nil {
			return err
		}
		if field != dvTimecode {
			if _, err := fmt.Fprintf(out, "  Subcode disagreement: %s; Subcode fallback: %s\n", s.subcodeDisagreement.text(), s.subcodeFallback.text()); err != nil {
				return err
			}
		}
	}
	for _, warning := range a.warnings {
		if _, err := fmt.Fprintln(out, "Warning:", warning); err != nil {
			return err
		}
	}
	return nil
}

func (c dvCount) text() string {
	if c.count == 0 {
		return "0"
	}
	return fmt.Sprintf("%d (first frame %d)", c.count, c.first)
}

type scanFormat struct {
	Container string `json:"container"`
	Codec     string `json:"codec"`
	DVType    int    `json:"dv_type"`
	System    string `json:"system"`
	Width     uint32 `json:"width"`
	Height    uint32 `json:"height"`
	FPSNum    uint32 `json:"fps_num"`
	FPSDen    uint32 `json:"fps_den"`
	Frames    int64  `json:"frames"`
}

func writeScan(ctx context.Context, out io.Writer, a *aviReader, path string, yearStart int, jsonOutput, verbose bool) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	v, p := a.streams[a.video], a.profile
	container := "AVI"
	if a.openDML {
		container = "OpenDML AVI"
	}
	if jsonOutput {
		result := struct {
			Source   string     `json:"source"`
			Format   scanFormat `json:"format"`
			Scenes   []scene    `json:"scenes"`
			Warnings []string   `json:"warnings"`
		}{
			Source: path,
			Format: scanFormat{container, strings.ToLower(v.handler), a.dvType, p.system, p.width, p.height, p.rate, p.scale, v.packets},
			Scenes: v.detector.scenes, Warnings: append([]string{}, a.warnings...),
		}
		encoder := json.NewEncoder(out)
		encoder.SetIndent("", "  ")
		return encoder.Encode(result)
	}
	if verbose {
		if err := writeInspection(out, a, path, yearStart); err != nil {
			return err
		}
	} else {
		if _, err := fmt.Fprintf(out, "File: %s\nContainer: %s\nDV Type: Type-%d\nCodec: %s\nSystem: %s\nResolution: %dx%d\nFrame Rate: %d/%d\nFrames: %d\nRecording Date: %d/%d valid frames\nRecording Time: %d/%d valid frames\nSMPTE Timecode: %d/%d valid frames\n",
			path, container, a.dvType, strings.ToLower(v.handler), p.system, p.width, p.height, p.rate, p.scale, v.packets,
			v.metadata[dvRecordingDate].valid, v.packets, v.metadata[dvRecordingTime].valid, v.packets, v.metadata[dvTimecode].valid, v.packets); err != nil {
			return err
		}
	}
	if _, err := fmt.Fprintf(out, "Duration: %s\nMode: %s\nDatecode Threshold: %s (+1s precision allowance)\n\nScenes: %d\n\n",
		frameDuration(v.packets, p), a.scan.mode, a.scan.threshold, len(v.detector.scenes)); err != nil {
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
	for _, s := range v.detector.scenes {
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
		for _, warning := range a.warnings {
			if _, err := fmt.Fprintln(out, "Warning:", warning); err != nil {
				return err
			}
		}
	}
	return nil
}

func frameDuration(frames int64, p dvProfile) string {
	ticks, rate := frames*int64(p.scale), int64(p.rate)
	seconds := ticks / rate
	milliseconds := ((ticks%rate)*1000 + rate/2) / rate
	if milliseconds == 1000 {
		seconds++
		milliseconds = 0
	}
	return fmt.Sprintf("%02d:%02d:%02d.%03d", seconds/3600, seconds/60%60, seconds%60, milliseconds)
}
