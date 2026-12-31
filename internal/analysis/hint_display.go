package analysis

import (
	"fmt"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/weeisc/phplsp/internal/config"
	"github.com/weeisc/phplsp/internal/index"
	"github.com/weeisc/phplsp/internal/lsp"
)

// Keep display-only PHPDoc types separate from the indexed PHP declaration.
type symbolHelp struct {
	traits                         string
	properties, methods, variables []string
	detail, summary, result        string
	params, returns, throws, other []string
	paramDocs                      map[string]string
}

var docParameter = regexp.MustCompile(`^(.*?)\s+((?:&)?(?:\.\.\.)?\$[\pL\pN_]+)(?:\s+(.*))?$`)
var conciseType = regexp.MustCompile(`^[?\\\pL_][\\\pL\pN_|&?\[\]]*$`)

func codeLabel(s string) string {
	if strings.Contains(s, "`") {
		return s
	}
	return "`" + s + "`"
}

func describeSymbol(s *index.Symbol) symbolHelp {
	h := symbolHelp{detail: s.Detail}
	if strings.Contains(s.Detail, "  ") {
		h.detail = layoutSignature(s.Detail, s.Params, false)
	}
	if s.Doc == "" {
		return h
	}
	lines := strings.Split(s.Doc, "\n")
	first := len(lines)
	fenced := false
	for i, line := range lines {
		if strings.HasPrefix(line, "```") {
			fenced = !fenced
		}
		if !fenced && strings.HasPrefix(line, "@") {
			first = i
			break
		}
	}
	h.summary = strings.TrimSpace(strings.Join(lines[:first], "\n"))
	for i := first; i < len(lines); {
		end := i + 1
		for end < len(lines) && !strings.HasPrefix(lines[end], "@") {
			end++
		}
		fields := strings.Fields(strings.Join(lines[i:end], " "))
		i = end
		if len(fields) < 2 {
			h.other = append(h.other, strings.Join(fields, " "))
			continue
		}
		tag, body := fields[0], strings.Join(fields[1:], " ")
		switch tag {
		case "@var":
			h.variables = append(h.variables, codeLabel(body))
		case "@property", "@property-read", "@property-write":
			if m := docParameter.FindStringSubmatch(body); m != nil {
				if s.Kind == lsp.SymbolProperty {
					h.summary = m[3]
					break
				}
				label := codeLabel(m[1]) + " " + codeLabel(m[2])
				if tag != "@property" {
					label += " (" + strings.TrimPrefix(tag, "@property-") + ")"
				}
				h.properties = append(h.properties, strings.TrimSpace(label+" "+m[3]))
			} else {
				h.properties = append(h.properties, codeLabel(body))
			}
		case "@method":
			if s.Kind != lsp.SymbolMethod {
				h.methods = append(h.methods, codeLabel(body))
			}
		case "@param":
			if m := docParameter.FindStringSubmatch(body); m != nil {
				name := strings.TrimLeft(m[2], "&.$")
				if h.paramDocs == nil {
					h.paramDocs = make(map[string]string)
				}
				h.paramDocs[name] = strings.TrimSpace(codeLabel(m[1]) + " " + m[3])
				h.params = append(h.params, strings.TrimSpace(codeLabel(m[1])+" "+codeLabel(m[2])+" "+m[3]))
			} else {
				h.params = append(h.params, codeLabel(body))
			}
		case "@return", "@throws", "@throw":
			typ := fields[1]
			// Keep complex types, including generic arguments and array shapes, intact.
			if !conciseType.MatchString(typ) || len(fields) > 2 && strings.HasPrefix(fields[2], "|") {
				typ = body
			}
			row := codeLabel(typ) + strings.TrimPrefix(body, typ)
			if tag == "@return" {
				h.returns = append(h.returns, row)
				if conciseType.MatchString(typ) && len(h.returns) == 1 {
					h.result = typ
				}
			} else {
				h.throws = append(h.throws, row)
			}
		default:
			h.other = append(h.other, codeLabel(tag)+" "+codeLabel(body))
		}
	}
	if h.result != "" && len(h.returns) == 1 && (s.Kind == lsp.SymbolMethod || s.Kind == lsp.SymbolFunction) && strings.HasSuffix(h.detail, ")") && !strings.Contains(h.detail, "\n") {
		h.detail += ": " + namespacePart.ReplaceAllString(strings.TrimPrefix(h.result, "\\"), "")
	}
	return h
}

func (h symbolHelp) documentation(showParams bool) *lsp.MarkupContent {
	var parts []string
	if h.summary != "" {
		parts = append(parts, h.summary)
	}
	group := func(title string, rows []string) {
		if len(rows) == 0 {
			return
		}
		if len(rows) == 1 {
			parts = append(parts, "**"+title+"**  "+rows[0])
			return
		}
		parts = append(parts, "**"+title+"**\n\n- "+strings.Join(rows, "\n- "))
	}
	if h.traits != "" {
		parts = append(parts, "**Traits**  "+codeLabel(h.traits))
	}
	group("Type", h.variables)
	group("Properties", h.properties)
	group("Methods", h.methods)
	if showParams {
		group("Parameters", h.params)
	}
	group("Returns", h.returns)
	group("Throws", h.throws)
	if len(h.other) > 0 {
		parts = append(parts, strings.Join(h.other, "  \n"))
	}
	if len(parts) == 0 {
		return nil
	}
	return &lsp.MarkupContent{Kind: lsp.MarkupMarkdown, Value: strings.Join(parts, "\n\n")}
}

func (h symbolHelp) hoverSignature(s *index.Symbol, idx *index.Index) string {
	label := h.detail
	if label == "" {
		return s.FQN
	}
	if (s.Kind == lsp.SymbolMethod || s.Kind == lsp.SymbolConstructor) && strings.HasPrefix(label, s.Name+"(") && !strings.Contains(label, "\n") {
		decl := s
		// A Facade may forward a static call to an instance method.
		if s.IsStatic && s.Container != "" {
			if owner := idx.FindType(s.Container); owner != nil {
				if m := owner.Methods[strings.ToLower(s.Name)]; m != nil && m.URI == s.URI && m.SelectionRange == s.SelectionRange {
					decl = m
				}
			}
		}
		prefix := ""
		if decl.Visibility != "" {
			prefix = decl.Visibility + " "
		}
		if decl.IsStatic {
			prefix += "static "
		}
		if decl.ReturnsReference {
			prefix += "function &"
		} else {
			prefix += "function "
		}
		label = prefix + label
	}
	if len(label) > 56 {
		return layoutSignature(label, s.Params, true)
	}
	return label
}

// Reuse the parser's parameter boundaries. Splitting on commas would
// break default arrays and strings. Leave comments and overloads intact.
func layoutSignature(label string, params []index.ParamInfo, multiline bool) string {
	if len(params) == 0 || strings.Contains(label, "\n") {
		return label
	}
	start, end := strings.Index(label, "("), strings.LastIndex(label, ")")
	if start < 0 || end <= start {
		return label
	}
	rest := strings.TrimSpace(label[start+1 : end])
	labels := make([]string, len(params))
	for i, p := range params {
		tail, ok := strings.CutPrefix(rest, p.Label)
		if !ok {
			return label
		}
		labels[i] = p.Label
		rest = strings.TrimSpace(tail)
		if rest != "" {
			if rest[0] != ',' {
				return label
			}
			rest = strings.TrimSpace(rest[1:])
		}
	}
	if rest != "" {
		return label
	}
	if multiline {
		return label[:start+1] + "\n    " + strings.Join(labels, ",\n    ") + "\n" + label[end:]
	}
	return label[:start+1] + strings.Join(labels, ", ") + label[end:]
}

func hoverSource(s *index.Symbol, idx *index.Index) string {
	path, ok := config.URIToPath(s.URI)
	if !ok || len(s.Definitions) > 1 {
		return ""
	}
	name := filepath.Base(path)
	if root := idx.RootPath(); root != "" {
		if rel, err := filepath.Rel(root, path); err == nil && filepath.IsLocal(rel) {
			name = filepath.ToSlash(rel)
		}
	}
	line := s.SelectionRange.Start.Line + 1
	name = strings.NewReplacer("[", "\\[", "]", "\\]").Replace(name)
	return fmt.Sprintf("**Source**  [%s:%d](<%s#L%d>)", name, line, s.URI, line)
}
