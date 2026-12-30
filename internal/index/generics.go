package index

import "strings"

// Template names are local to a declaration. In resolved patterns "$T"
// cannot be confused with an imported class named T.
type Template struct {
	Name, Bound string
}

type GenericSignature struct {
	Templates []Template
	Params    []string
	Result    string
}

// SplitType keeps separators inside generic arguments local to the argument.
func SplitType(typ string, sep byte) []string {
	if !strings.ContainsAny(typ, "<{") {
		return strings.Split(typ, string(sep))
	}
	var parts []string
	start, depth := 0, 0
	for i := 0; i < len(typ); i++ {
		switch typ[i] {
		case '<', '{':
			depth++
		case '>', '}':
			depth--
		case sep:
			if depth == 0 {
				parts = append(parts, typ[start:i])
				start = i + 1
			}
		}
	}
	return append(parts, typ[start:])
}

func CompositeType(typ string) bool {
	if !strings.ContainsAny(typ, "|&") {
		return false
	}
	return !strings.ContainsAny(typ, "<{") || len(SplitType(typ, '|')) > 1 || len(SplitType(typ, '&')) > 1
}

// Value atoms can be retained for flow analysis without turning them into
// names in the current namespace.
func ValueAtom(s string) bool {
	switch s {
	case "int", "float", "string", "bool", "true", "false", "array", "null", "resource", "class-string":
		return true
	}
	return false
}

// GenericParts splits at top-level commas only, preserving nested arguments.
func GenericParts(typ string) (string, []string) {
	base, tail, ok := strings.Cut(typ, "<")
	if !ok {
		return typ, nil
	}
	if base == "" || !strings.HasSuffix(tail, ">") {
		return "", nil
	}
	tail = strings.TrimSuffix(tail, ">")
	var args []string
	start, depth := 0, 0
	for i, c := range tail {
		switch c {
		case '<', '{':
			depth++
		case '>', '}':
			depth--
			if depth < 0 {
				return "", nil
			}
		case ',':
			if depth == 0 {
				if i == start || len(args) >= 15 {
					return "", nil
				}
				args = append(args, tail[start:i])
				start = i + 1
			}
		}
	}
	if depth != 0 || start == len(tail) {
		return "", nil
	}
	return base, append(args, tail[start:])
}

func (sc *FileScope) DocumentedType(raw string) string {
	return sc.pattern(raw, nil, 0)
}

func (sc *FileScope) pattern(raw string, templates []Template, depth int) string {
	if depth > 10 || raw == "" || len(raw) > 2048 {
		return ""
	}
	raw = strings.TrimSpace(raw)
	if strings.Contains(raw, "|") {
		if parts := SplitType(raw, '|'); len(parts) > 1 {
			if len(parts) > 24 {
				return ""
			}
			var values []string
			nullable, scalar := false, false
			for _, part := range parts {
				part = strings.TrimSpace(part)
				if strings.EqualFold(part, "null") {
					nullable = true
					continue
				}
				if strings.HasPrefix(part, "(") && strings.HasSuffix(part, ")") {
					part = part[1 : len(part)-1]
				}
				value := sc.pattern(part, templates, depth+1)
				if value == "" {
					return ""
				}
				scalar = scalar || ValueAtom(value)
				values = append(values, value)
			}
			if nullable && scalar {
				values = append(values, "null")
			}
			return MergeTypes(values...)
		}
	}
	if strings.HasPrefix(raw, "array{") && strings.HasSuffix(raw, "}") && !CompositeType(raw) {
		fields := ShapeFields(raw)
		for i := range fields {
			fields[i].Type = sc.pattern(fields[i].Type, templates, depth+1)
		}
		return ShapeType(fields)
	}
	if strings.HasPrefix(raw, "?") && depth > 0 && ValueAtom(raw[1:]) {
		return raw[1:] + "|null"
	}
	raw = strings.TrimPrefix(raw, "?")
	if elem, ok := strings.CutSuffix(raw, "[]"); ok {
		if value := sc.pattern(elem, templates, depth+1); value != "" {
			return "array<" + value + ">"
		}
		return ""
	}
	base, args := GenericParts(raw)
	if len(args) == 0 {
		if depth > 0 && (base == "mixed" || ValueAtom(strings.ToLower(base))) {
			return strings.ToLower(base)
		}
		for _, t := range templates {
			if base == t.Name {
				return "$" + base
			}
		}
		if strings.HasPrefix(base, "$") && base != "$this" {
			return ""
		}
		return sc.ObjectType(base)
	}
	switch base {
	case "array", "list", "non-empty-list", "non-empty-array":
		base = "array"
	case "iterable":
	case "class-string":
		if len(args) != 1 {
			return ""
		}
	default:
		base = sc.ObjectType(base)
		if !className.MatchString(base) {
			return ""
		}
	}
	// Array and Laravel collection receivers carry the value type. The key
	// may be a union and must never be interpreted as another receiver.
	if base == "array" || base == "iterable" || base == collection || base == SupportCollection {
		if len(args) > 2 {
			return ""
		}
		args = args[len(args)-1:]
	}
	for i, arg := range args {
		args[i] = sc.pattern(arg, templates, depth+1)
		if args[i] == "" {
			return ""
		}
	}
	return base + "<" + strings.Join(args, ",") + ">"
}

func (sc *FileScope) templates(doc string) []Template {
	if !strings.Contains(doc, "@template") {
		return nil
	}
	var out []Template
	for _, line := range strings.Split(doc, "\n") {
		f := strings.Fields(strings.TrimLeft(line, " \t/*"))
		if len(f) < 2 || (f[0] != "@template" && f[0] != "@template-covariant" && f[0] != "@template-contravariant") || !className.MatchString(f[1]) || strings.Contains(f[1], "\\") {
			continue
		}
		t := Template{Name: f[1]}
		if len(f) >= 4 && (f[2] == "of" || f[2] == "as") {
			t.Bound = sc.ObjectType(f[3])
			if t.Bound == "" && f[3] != "object" && f[3] != "mixed" {
				continue
			}
		}
		out = append(out, t)
	}
	return out
}

func (sc *FileScope) attachGenerics(ts *TypeSymbol) {
	for _, line := range strings.Split(ts.Doc, "\n") {
		line = strings.TrimLeft(line, " \t/*")
		if !strings.HasPrefix(line, "@extends") && !strings.HasPrefix(line, "@implements") {
			continue
		}
		tag := strings.Fields(line)[0]
		base := sc.pattern(DocType(line, tag, ""), ts.Templates, 0)
		name, _, ok := strings.Cut(base, "<")
		if !ok {
			continue
		}
		if strings.EqualFold(name, ts.Parent) {
			ts.GenericBases = append(ts.GenericBases, base)
		}
		for _, iface := range ts.Interfaces {
			if strings.EqualFold(name, iface) {
				ts.GenericBases = append(ts.GenericBases, base)
			}
		}
	}
	for _, sym := range ts.Methods {
		sc.attachSignature(sym, ts.Templates, "@return")
	}
	if len(ts.Templates) > 0 {
		for _, sym := range ts.Properties {
			sc.attachSignature(sym, ts.Templates, "@var")
		}
	}
}

func (sc *FileScope) attachSignature(sym *Symbol, class []Template, tag string) {
	if sym.Doc == "" || sym.Virtual {
		return
	}
	local := sc.templates(sym.Doc)
	if len(class)+len(local) == 0 {
		return
	}
	all := append(local[:len(local):len(local)], class...)
	g := &GenericSignature{Templates: local, Params: make([]string, len(sym.Params))}
	for i, p := range sym.Params {
		g.Params[i] = sc.pattern(DocType(sym.Doc, "@param", "$"+p.Name), all, 0)
	}
	g.Result = sc.pattern(DocType(sym.Doc, tag, ""), all, 0)
	if strings.Contains(g.Result, "$") {
		// Keep the native declaration as the fallback for unresolved calls.
		if sym.NativeType == "" || sym.NativeType == "mixed" || sym.NativeType == "object" {
			sym.ObjectType = ""
		} else if strings.Contains(sym.ObjectType, "<") {
			sym.ObjectType, _, _ = strings.Cut(sym.ObjectType, "<")
		}
	} else if !strings.EqualFold(sym.Name, "__construct") {
		return
	}
	sym.Generic = g
}

func (sc *FileScope) virtualGeneric(ts *TypeSymbol, sym *Symbol, raw string) {
	if len(ts.Templates) == 0 {
		return
	}
	pattern := sc.pattern(raw, ts.Templates, 0)
	if strings.Contains(pattern, "$") {
		sym.Generic = &GenericSignature{Result: pattern}
		sym.ObjectType = ""
	}
}
