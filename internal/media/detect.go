package media

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/k-danil/go-astits/v3/ts"
)

// detectContainer probes content; extensions never authorize a parser by themselves.
func detectContainer(ctx context.Context, f *os.File) (string, int, error) {
	info, err := f.Stat()
	if err != nil {
		return "", 0, err
	}
	if !info.Mode().IsRegular() {
		return "", 0, fmt.Errorf("source must be a regular media file")
	}
	var header [12]byte
	n, err := f.ReadAt(header[:], 0)
	if err != nil && err != io.EOF {
		return "", 0, err
	}
	if n >= 12 && string(header[:4]) == "RIFF" && string(header[8:12]) == "AVI " {
		return "AVI", 0, nil
	}
	if n >= 4 && bytes.Equal(header[:4], []byte{0, 0, 1, 0xba}) {
		return "", 0, fmt.Errorf("MPEG Program Stream detected; only HDV MPEG transport streams and DV AVI are supported")
	}
	if n >= 4 && bytes.Equal(header[:4], []byte{0, 0, 1, 0xb3}) {
		return "", 0, fmt.Errorf("MPEG video elementary stream detected; HDV input must contain an MPEG transport stream")
	}
	pb, err := ts.NewPacketBuffer(ctx, io.NewSectionReader(f, 0, min(info.Size(), 64<<10)), ts.PacketBufferConfig{})
	if err != nil {
		return "", 0, fmt.Errorf("unrecognized or truncated media content (%s): %w", filepath.Ext(f.Name()), err)
	}
	p := ts.NewPacket()
	defer p.Close()
	if err := pb.Next(p); err != nil {
		return "", 0, fmt.Errorf("invalid MPEG transport content: %w", err)
	}
	return "MPEG-TS", int(pb.PacketSize()), nil
}

func extensionWarning(path, container string) string {
	ext := strings.ToLower(filepath.Ext(path))
	avi := ext == ".avi"
	transport := ext == ".ts" || ext == ".m2t" || ext == ".mts" || ext == ".m2ts" || ext == ".mpg" || ext == ".mpeg"
	if (avi && container != "AVI") || (transport && container == "AVI") {
		return fmt.Sprintf("extension %s does not match detected %s content; using content", ext, container)
	}
	return ""
}
