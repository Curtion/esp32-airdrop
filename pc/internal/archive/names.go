package archive

import (
	"strings"
	"unicode/utf8"
)

func baseName(name string, dir bool) (string, error) {
	if dir && (name == "." || name == "./") {
		return "", nil
	}
	if dir {
		name = strings.TrimSuffix(name, "/")
	}
	if !utf8.ValidString(name) {
		return "", ErrInvalid
	}
	var base string
	for part := range strings.SplitSeq(strings.TrimPrefix(name, "./"), "/") {
		if part == "" || len(part) > 255 || strings.HasSuffix(part, ".") || strings.HasSuffix(part, " ") {
			return "", ErrInvalid
		}
		for _, r := range part {
			if r < 32 || r == 127 || strings.ContainsRune("\\:*?\"<>|", r) {
				return "", ErrInvalid
			}
		}
		device, _, _ := strings.Cut(part, ".")
		device = strings.ToUpper(strings.TrimRight(device, " "))
		switch device {
		case "CON", "PRN", "AUX", "NUL", "CONIN$", "CONOUT$":
			return "", ErrInvalid
		}
		if strings.HasPrefix(device, "COM") || strings.HasPrefix(device, "LPT") {
			suffix := []rune(device[3:])
			if len(suffix) == 1 && strings.ContainsRune("123456789¹²³", suffix[0]) {
				return "", ErrInvalid
			}
		}
		base = part
	}
	return base, nil
}
