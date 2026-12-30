package index

import (
	"strconv"
	"strings"
)

// ShapeField is kept in source order for completion and tuple indexes.
type ShapeField struct {
	Key, Type string
	Optional  bool
}

func ShapeKey(raw string) string {
	if len(raw) >= 2 && (raw[0] == '\'' || raw[0] == '"') && raw[len(raw)-1] == raw[0] {
		raw = raw[1 : len(raw)-1]
	}
	if raw == "" || strings.ContainsAny(raw, " \t\r\n{}[](),:<>|&?$'\"\\") {
		return ""
	}
	return raw
}

// Parse both PHPDoc and normalized array shapes. A malformed shape must
// never turn the next @param or part of a nested type into another key.
func ShapeFields(typ string) []ShapeField {
	if !strings.HasPrefix(typ, "array{") || !strings.HasSuffix(typ, "}") || len(typ) > 4096 {
		return nil
	}
	body := strings.TrimSuffix(typ[6:len(typ)-1], ",")
	parts := SplitType(body, ',')
	if len(parts) > 64 {
		return nil
	}
	fields := make([]ShapeField, 0, len(parts))
	seen := map[string]bool{}
	for i, part := range parts {
		pair := SplitType(part, ':')
		f := ShapeField{Key: strconv.Itoa(i), Type: part}
		if len(pair) == 2 {
			key, optional := strings.CutSuffix(pair[0], "?")
			f = ShapeField{Key: ShapeKey(key), Optional: optional, Type: pair[1]}
		}
		if len(pair) > 2 || f.Key == "" || f.Type == "" || seen[f.Key] {
			return nil
		}
		seen[f.Key] = true
		fields = append(fields, f)
	}
	return fields
}

func ShapeType(fields []ShapeField) string {
	if len(fields) == 0 || len(fields) > 64 {
		return ""
	}
	var b strings.Builder
	b.WriteString("array{")
	for i, f := range fields {
		if f.Type == "" || f.Key == "" {
			return ""
		}
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(f.Key)
		if f.Optional {
			b.WriteByte('?')
		}
		b.WriteByte(':')
		b.WriteString(f.Type)
		if b.Len() >= 4096 {
			return ""
		}
	}
	b.WriteByte('}')
	return b.String()
}

// Only keys present in every alternative can be offered without guessing.
func CommonFields(typ string) []ShapeField {
	if !strings.HasPrefix(typ, "array{") {
		return nil
	}
	parts := SplitType(typ, '|')
	fields := ShapeFields(parts[0])
	for _, part := range parts[1:] {
		other := ShapeFields(part)
		kept := fields[:0]
		for _, f := range fields {
			for _, g := range other {
				if f.Key == g.Key {
					f.Type = MergeTypes(f.Type, g.Type)
					f.Optional = f.Optional || g.Optional
					if f.Type != "" {
						kept = append(kept, f)
					}
					break
				}
			}
		}
		fields = kept
	}
	return fields
}
