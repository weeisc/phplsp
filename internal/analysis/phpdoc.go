package analysis

import (
	"bytes"
	"regexp"
	"strings"

	tree_sitter "github.com/tree-sitter/go-tree-sitter"

	"github.com/weeisc/phplsp/internal/index"
)

var docTag = regexp.MustCompile(`^\s*(?:/\*\*|\*)\s*@(param(?:-out)?|return|throws|var|property(?:-read|-write)?|extends|implements|mixin|template(?:-covariant|-contravariant)?\s+[\pL_][\pL_0-9]*\s+(?:of|as))\s+`)
var docName = regexp.MustCompile(`\\?[a-zA-Z_\x{80}-\x{10ffff}][a-zA-Z_0-9\\\x{80}-\x{10ffff}]*`)
var docSee = regexp.MustCompile(`^\s*(?:/\*\*|\*)\s*@see\s+(` + docName.String() + `)(?:::(\$?[\pL_][\pL_0-9]*(?:\(\))?))?(?:\s|\*/|$)`)

// Restrict lookup to the type expression on this tag's line. In particular,
// descriptions, parameter names and array-shape keys are not class references.
func docTarget(n *tree_sitter.Node, src []byte, off int, sc *index.FileScope, enclosing string, idx *index.Index) *index.Symbol {
	raw := src[n.StartByte():n.EndByte()]
	if !bytes.HasPrefix(raw, []byte("/*")) {
		return nil
	}
	at := off - int(n.StartByte())
	start := bytes.LastIndexByte(raw[:at], '\n') + 1
	line, _, _ := bytes.Cut(raw[start:], []byte("\n"))
	tag := docTag.FindIndex(line)
	if tag == nil {
		return seeTarget(line, at-start, sc, enclosing, idx)
	}
	typ := line[tag[1]:]
	at -= start + tag[1]
	if at < 0 {
		return nil
	}
	depth := 0
scan:
	for i, b := range typ {
		switch b {
		case '<', '(', '{', '[':
			depth++
		case '>', ')', '}', ']':
			depth--
		case ' ', '\t', '\r':
			if depth != 0 {
				continue
			}
			left := bytes.TrimSpace(typ[:i])
			right := bytes.TrimSpace(typ[i:])
			if len(left) > 0 && len(right) > 0 && (strings.ContainsRune("|&", rune(left[len(left)-1])) || strings.ContainsRune("|&", rune(right[0]))) {
				continue
			}
			typ = typ[:i]
			break scan
		}
	}
	if at > len(typ) {
		return nil
	}
	for _, span := range docName.FindAllIndex(typ, -1) {
		a, b := span[0], span[1]
		if at < a || at > b {
			continue
		}
		if a > 0 && strings.ContainsRune("$-'\"", rune(typ[a-1])) || b < len(typ) && strings.ContainsRune(":-'\"", rune(typ[b])) {
			return nil
		}
		name := string(typ[a:b])
		cls := sc.ObjectType(name)
		switch cls {
		case "self", "static", "parent":
			cls = resolveStaticTargetClass(cls, sc, enclosing, idx)
		case "":
			return nil
		}
		if ts := idx.FindType(cls); ts != nil {
			return &ts.Symbol
		}
	}
	return nil
}

// @see can also point to a URL. Only resolve a complete PHP reference at the
// start of the tag, and keep the class and member click targets separate.
func seeTarget(line []byte, at int, sc *index.FileScope, enclosing string, idx *index.Index) *index.Symbol {
	m := docSee.FindSubmatchIndex(line)
	if m == nil || at < m[2] {
		return nil
	}
	cls := resolveStaticTargetClass(string(line[m[2]:m[3]]), sc, enclosing, idx)
	if at <= m[3] {
		if t := idx.FindType(cls); t != nil {
			return &t.Symbol
		}
		return nil
	}
	if m[4] < 0 || at < m[4] || at > m[5] {
		return nil
	}
	member := string(line[m[4]:m[5]])
	if strings.HasPrefix(member, "$") {
		return idx.FindProperty(cls, member)
	}
	if method, ok := strings.CutSuffix(member, "()"); ok {
		return idx.FindMethod(cls, method)
	}
	return idx.FindClassConst(cls, member)
}
