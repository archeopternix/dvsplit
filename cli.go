package main

import (
	"context"
	"fmt"
	"io"
	"strconv"
	"strings"
)

func run(ctx context.Context, args []string, out io.Writer) error {
	const inspectUsage = "Usage: dvsplit inspect [--year-start <year>] <file.avi>\n\nInspect DV25 AVI and per-frame recording metadata.\n--year-start defaults to 1970 (years 1970-2069); allowed range: 1-9900."
	const usage = inspectUsage + "\nOnly inspect is implemented; scan and split are planned for later phases."
	if len(args) == 0 || (len(args) == 1 && (args[0] == "help" || args[0] == "--help" || args[0] == "-h")) {
		_, err := fmt.Fprintln(out, usage)
		return err
	}
	if args[0] != "inspect" {
		return fmt.Errorf("unknown or unavailable command %q; use dvsplit --help", args[0])
	}
	if len(args) == 2 && (args[1] == "--help" || args[1] == "-h") {
		_, err := fmt.Fprintln(out, inspectUsage)
		return err
	}
	yearStart, path, options, yearSeen := 1970, "", true, false
	for i := 1; i < len(args); i++ {
		arg := args[i]
		if options && arg == "--" {
			options = false
			continue
		}
		if options && (arg == "--year-start" || strings.HasPrefix(arg, "--year-start=")) {
			if yearSeen {
				return fmt.Errorf("--year-start specified more than once")
			}
			yearSeen = true
			value := strings.TrimPrefix(arg, "--year-start=")
			if arg == "--year-start" {
				i++
				if i == len(args) {
					return fmt.Errorf("--year-start requires a year")
				}
				value = args[i]
			}
			var err error
			yearStart, err = strconv.Atoi(value)
			if err != nil || yearStart < 1 || yearStart > 9900 {
				return fmt.Errorf("invalid --year-start %q: expected an integer from 1 to 9900", value)
			}
			continue
		}
		if options && strings.HasPrefix(arg, "--") {
			return fmt.Errorf("unknown inspect option %q", arg)
		}
		if arg == "" || path != "" {
			return fmt.Errorf("expected one source file: dvsplit inspect [--year-start <year>] <file.avi>")
		}
		path = arg
	}
	if path == "" {
		return fmt.Errorf("expected one source file: dvsplit inspect [--year-start <year>] <file.avi>")
	}
	a, err := inspectAVI(ctx, path, yearStart)
	if err != nil {
		return err
	}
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
	_, err = fmt.Fprintf(out, "File: %s\nContainer: %s\nVideo Stream: %02d\nFourCC: %s\nAVI Type: Type-%d\nAudio Streams: %s\nSystem: %s\nResolution: %dx%d\nFrame Rate: %d/%d\nTimebase: %d/%d\nVideo Frames: %d\nDV Frame Size: %d\nAVI Index: %s\nRecording Year Window: %d-%d\n",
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
