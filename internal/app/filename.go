package app

import (
	"fmt"
	"path/filepath"
	"strings"
	"unicode"
	"unicode/utf16"
)

type filenamePart struct {
	text  string
	token bool
}

// Naming composes wizard filenames. A zero width omits that number.
type Naming struct {
	Start, Digits, FrameDigits int
	Timestamp, Prefix          string
	ClipIndex                  bool
}

func (n Naming) render(source, ext string, offset int, frame int64, recorded *string) (string, string, bool, error) {
	parts := []filenamePart{{"<name>", true}}
	if n.Digits > 0 {
		parts = append(parts, filenamePart{text: fmt.Sprintf("_%0*d", n.Digits, n.Start+offset)})
	}
	if n.Timestamp != "" {
		stamp, err := parseFilenamePattern(n.Timestamp)
		if err != nil {
			return "", "", false, err
		}
		parts = append(parts, filenamePart{text: "_"})
		if recorded == nil {
			// A missing timestamp should contribute just one "unknown".
			stamp = stamp[:1]
		}
		parts = append(parts, stamp...)
	}
	if n.FrameDigits > 0 {
		parts = append(parts, filenamePart{text: fmt.Sprintf("_%s%0*d", n.Prefix, n.FrameDigits, frame)})
	}
	if n.ClipIndex {
		parts = append(parts, filenamePart{text: fmt.Sprintf("_%03d", offset+1)})
	}
	return renderFilename(parts, source, ext, offset+1, recorded)
}

// Preview returns the first three filenames and checks the entire plan for collisions.
func (n Naming) Preview(plan *SplitResult) ([]string, error) {
	var preview []string
	var collision error
	seen := make(map[string]int)
	for i, s := range plan.Scenes {
		name, _, _, err := n.render(plan.Source, filepath.Ext(s.OutputFile), i, s.StartFrame, s.Recorded)
		if err != nil {
			return preview, err
		}
		if i < 3 {
			preview = append(preview, name)
		}
		key := strings.ToUpper(name)
		if previous := seen[key]; previous != 0 && collision == nil {
			collision = fmt.Errorf("Clips %d and %d both use %q. Choose unique names.", previous, i+1, name)
		}
		seen[key] = i + 1
		if collision != nil && len(preview) == 3 {
			break
		}
	}
	return preview, collision
}

func parseFilenamePattern(pattern string) ([]filenamePart, error) {
	if strings.TrimSpace(pattern) == "" {
		return nil, fmt.Errorf("filename pattern is empty")
	}
	if strings.ContainsAny(pattern, "/\\") || (len(pattern) >= 2 && pattern[1] == ':' &&
		strings.ContainsRune("ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz", rune(pattern[0]))) {
		return nil, fmt.Errorf("filename pattern must be a basename")
	}

	var parts []filenamePart
	var literal strings.Builder
	quoted := false
	for len(pattern) != 0 {
		if pattern[0] == '\'' {
			if strings.HasPrefix(pattern, "''") {
				literal.WriteByte('\'')
				pattern = pattern[2:]
				continue
			}
			quoted = !quoted
			pattern = pattern[1:]
			continue
		}
		if !quoted {
			if token := filenameToken(pattern); token != "" {
				if literal.Len() != 0 {
					parts = append(parts, filenamePart{text: literal.String()})
					literal.Reset()
				}
				parts = append(parts, filenamePart{text: token, token: true})
				pattern = pattern[len(token):]
				continue
			}
			if pattern[0] == '<' {
				end := strings.IndexAny(pattern[1:], "<>'")
				if end >= 0 && pattern[end+1] == '>' {
					return nil, fmt.Errorf("unknown filename placeholder %q", pattern[:end+2])
				}
			}
		}
		literal.WriteByte(pattern[0])
		pattern = pattern[1:]
	}
	if quoted {
		return nil, fmt.Errorf("unterminated quoted text in filename pattern")
	}
	if literal.Len() != 0 {
		parts = append(parts, filenamePart{text: literal.String()})
	}
	return parts, nil
}

func filenameToken(pattern string) string {
	if pattern[0] == '0' {
		return pattern[:len(pattern)-len(strings.TrimLeft(pattern, "0"))]
	}
	for _, token := range []string{"<name>", "yyyy", "sss", "yy", "MM", "dd", "hh", "mm", "ss"} {
		if strings.HasPrefix(pattern, token) {
			return token
		}
	}
	return ""
}

// ExampleFilename renders scene one with unavailable recording metadata.
func ExampleFilename(pattern, source, extension string) (string, error) {
	parts, err := parseFilenamePattern(pattern)
	if err != nil {
		return "", err
	}
	name, _, _, err := renderFilename(parts, source, extension, 1, nil)
	return name, err
}

func renderFilename(parts []filenamePart, source, extension string, index int, recorded *string) (name, original string, missingDate bool, err error) {
	var stem strings.Builder
	for _, part := range parts {
		switch {
		case !part.token:
			stem.WriteString(part.text)
		case part.text == "<name>":
			base := filepath.Base(source)
			stem.WriteString(strings.TrimSuffix(base, filepath.Ext(base)))
		case part.text[0] == '0':
			fmt.Fprintf(&stem, "%0*d", len(part.text), index)
		case recorded == nil:
			missingDate = true
			stem.WriteString("unknown")
		default:
			stem.WriteString(recordingToken(part.text, *recorded))
		}
	}
	original = stem.String()
	clean := strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || strings.ContainsRune(`<>:"/\\|?*`, r) {
			return '-'
		}
		return r
	}, original)
	clean = strings.TrimRight(clean, " .")
	if clean == "" || reservedFilename(clean) {
		return "", original, missingDate, fmt.Errorf("invalid filename stem %q", clean)
	}
	name = clean + extension
	if len(utf16.Encode([]rune(name))) > 255 {
		return "", original, missingDate, fmt.Errorf("filename exceeds 255 UTF-16 code units")
	}
	return name, original, missingDate, nil
}

// Recorded comes from the detector as YYYY-MM-DDThh:mm:ss with second precision.
func recordingToken(token, recorded string) string {
	switch token {
	case "yyyy":
		return recorded[:4]
	case "yy":
		return recorded[2:4]
	case "MM":
		return recorded[5:7]
	case "dd":
		return recorded[8:10]
	case "hh":
		return recorded[11:13]
	case "mm":
		return recorded[14:16]
	case "ss":
		return recorded[17:19]
	default:
		return "000"
	}
}

func reservedFilename(name string) bool {
	base, _, _ := strings.Cut(name, ".")
	base = strings.ToUpper(strings.TrimRight(base, " "))
	switch base {
	case "CON", "PRN", "AUX", "NUL", "CONIN$", "CONOUT$":
		return true
	}
	for _, prefix := range []string{"COM", "LPT"} {
		if suffix, ok := strings.CutPrefix(base, prefix); ok && len([]rune(suffix)) == 1 &&
			strings.Contains("123456789¹²³", suffix) {
			return true
		}
	}
	return false
}
