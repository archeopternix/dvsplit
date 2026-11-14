package main

import (
	"context"
	"fmt"
	"io"
	"strings"
)

func run(ctx context.Context, args []string, out io.Writer) error {
	const usage = "Usage: dvsplit inspect <file.avi>\n\nInspect DV25 AVI Type-1/Type-2 and OpenDML files.\nOnly inspect is implemented; scan and split are planned for later phases."
	if len(args) == 0 || (len(args) == 1 && (args[0] == "help" || args[0] == "--help" || args[0] == "-h")) {
		_, err := fmt.Fprintln(out, usage)
		return err
	}
	if args[0] != "inspect" {
		return fmt.Errorf("unknown or unavailable command %q; use dvsplit --help", args[0])
	}
	if len(args) == 2 && (args[1] == "--help" || args[1] == "-h") {
		_, err := fmt.Fprintln(out, "Usage: dvsplit inspect <file.avi>")
		return err
	}
	if len(args) == 3 && args[1] == "--" {
		args = []string{args[0], args[2]}
	}
	if len(args) != 2 || args[1] == "" || strings.HasPrefix(args[1], "--") {
		return fmt.Errorf("expected one source file: dvsplit inspect <file.avi>")
	}
	a, err := inspectAVI(ctx, args[1])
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
	_, err = fmt.Fprintf(out, "File: %s\nContainer: %s\nVideo Stream: %02d\nFourCC: %s\nAVI Type: Type-%d\nAudio Streams: %s\nSystem: %s\nResolution: %dx%d\nFrame Rate: %d/%d\nTimebase: %d/%d\nVideo Frames: %d\nDV Frame Size: %d\nAVI Index: %s\nRecording Date: Not inspected (Phase 2)\nRecording Time: Not inspected (Phase 2)\nSMPTE Timecode: Not inspected (Phase 2)\n",
		args[1], container, a.video, strings.ToLower(v.handler), a.dvType, audio,
		a.profile.system, a.profile.width, a.profile.height, a.profile.rate, a.profile.scale,
		a.profile.scale, a.profile.rate, v.packets, a.profile.frameSize, a.indexDescription)
	if err != nil {
		return err
	}
	for _, warning := range a.warnings {
		if _, err := fmt.Fprintln(out, "Warning:", warning); err != nil {
			return err
		}
	}
	return nil
}
