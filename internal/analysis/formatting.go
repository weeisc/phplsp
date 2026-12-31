package analysis

import (
	"bytes"
	"context"
	"strings"

	tree_sitter "github.com/tree-sitter/go-tree-sitter"
	"github.com/weeisc/phplsp/internal/document"
	"github.com/weeisc/phplsp/internal/lsp"
)

// Only edit whitespace between PHP syntax nodes. Literals and comments
// remain single, opaque tokens even when they span multiple lines.
type formatToken struct {
	kind, parent string
	start, end   int
	depth        int
	block, named bool
}

func FormatPHP(ctx context.Context, v document.View, opt lsp.FormattingOptions, selection *lsp.Range, trigger string) []lsp.TextEdit {
	if v.Root == nil || ctx.Err() != nil || strings.HasSuffix(strings.ToLower(v.URI), ".blade.php") {
		return nil
	}
	if v.Root.HasError() && trigger != "\n" {
		return nil
	}
	// Moving a magic line constant would change its value. Byte offsets
	// are also significant for data following __halt_compiler().
	split := trigger == ""
	if bytes.Contains(v.Src, []byte("__")) {
		lower := bytes.ToLower(v.Src)
		if bytes.Contains(lower, []byte("__halt_compiler")) {
			return nil
		}
		split = split && !bytes.Contains(lower, []byte("__line__"))
	}
	if first := v.Root.NamedChild(0); first == nil || first.Kind() != "php_tag" {
		return nil
	}
	// A closing tag followed by output or another PHP island belongs to
	// a template. Ignore tag-like text inside strings and comments.
	for pos := 0; pos < len(v.Src); {
		i := bytes.Index(v.Src[pos:], []byte("?>"))
		if i < 0 {
			break
		}
		pos += i + 2
		n := v.Root.DescendantForByteRange(uint(pos-2), uint(pos))
		if n != nil && (n.Kind() == "php_end_tag" || n.Kind() == "text_interpolation") &&
			pos < len(v.Src) && string(v.Src[pos:]) != "\n" && string(v.Src[pos:]) != "\r\n" {
			return nil
		}
	}
	unit := "\t"
	if opt.TabSize < 1 || opt.TabSize > 16 {
		opt.TabSize = 4
	}
	if opt.InsertSpaces {
		unit = strings.Repeat(" ", opt.TabSize)
	}
	start, end := 0, len(v.Src)
	if selection != nil {
		start = v.Lines.OffsetFromPosition(selection.Start, v.Encoding)
		end = v.Lines.OffsetFromPosition(selection.End, v.Encoding)
		if trigger != "" {
			if trigger != ";" && trigger != "}" && trigger != "\n" {
				return nil
			}
			if end == 0 || trigger != "\n" && v.Src[end-1] != trigger[0] {
				return nil
			}
			start = v.Lines.OffsetFromPosition(lsp.Position{Line: selection.Start.Line}, v.Encoding)
			if trigger == "\n" {
				return formatNewline(v, start, unit)
			}
			token := v.Root.DescendantForByteRange(uint(end-1), uint(end))
			if token == nil || token.Kind() != trigger || trigger == "}" && !formatBlock(token.Parent().Kind()) {
				return nil
			}
		}
		if start >= end {
			return nil
		}
	}
	scan := bytes.LastIndexByte(v.Src[:start], '\n') + 1
	eol := lineEnding(v)
	type gapEdit struct {
		start, end int
		text       string
	}
	var gaps []gapEdit
	edit := func(a, b int, gap string) {
		if a >= start && b <= end && string(v.Src[a:b]) != gap {
			gaps = append(gaps, gapEdit{a, b, gap})
		}
	}
	var prev formatToken
	emit := func(tok formatToken) {
		if tok.start >= end || tok.start < scan {
			prev = tok
			return
		}
		a := prev.end
		if prev.kind == "" {
			a = scan
		}
		raw := v.Src[a:tok.start]
		if len(bytes.Trim(raw, " \r\n\t")) != 0 {
			prev = tok
			return
		}
		last := bytes.LastIndexByte(raw, '\n')
		switch {
		case last >= 0 || prev.kind == "":
			if last >= 0 && opt.TrimTrailingWhitespace && a >= start {
				lines := bytes.Split(raw[:last+1], []byte("\n"))
				for i := 0; i < len(lines)-1; i++ {
					lines[i] = bytes.TrimRight(lines[i], " \t\r")
				}
				edit(a, tok.start, string(bytes.Join(lines, []byte(eol)))+strings.Repeat(unit, tok.depth))
			} else {
				edit(a+last+1, tok.start, strings.Repeat(unit, tok.depth))
			}
		case split && formatBreak(prev, tok):
			edit(a, tok.start, eol+strings.Repeat(unit, tok.depth))
		default:
			edit(a, tok.start, formatGap(prev, tok))
		}
		prev = tok
	}
	var walk func(*tree_sitter.Node, string, int, bool)
	walk = func(n *tree_sitter.Node, parent string, depth int, continued bool) {
		if ctx.Err() != nil || int(n.EndByte()) <= scan || int(n.StartByte()) >= end {
			return
		}
		kind := n.Kind()
		count := n.ChildCount()
		switch kind {
		case "string", "encapsed_string", "heredoc", "nowdoc", "shell_command_expression", "comment", "variable_name", "qualified_name", "relative_name", "namespace_name", "cast_type", "text", "text_interpolation":
			count = 0
		}
		if count == 0 {
			if kind == "text_interpolation" {
				kind = "php_end_tag"
			}
			if n.EndByte() == n.StartByte() {
				return
			}
			t := formatToken{kind: kind, parent: parent, start: int(n.StartByte()), end: int(n.EndByte()), depth: depth}
			if kind == "{" || kind == "}" {
				t.block = formatBlock(parent)
				if t.block && kind == "{" {
					if owner := n.Parent().Parent(); owner != nil {
						switch owner.Kind() {
						case "class_declaration", "interface_declaration", "trait_declaration", "enum_declaration", "method_declaration", "function_definition":
							t.named = true
						}
					}
				}
			}
			emit(t)
			return
		}
		nested := formatBlock(kind)
		continuation := false
		switch kind {
		case "arguments", "formal_parameters", "array_creation_expression", "list_literal", "parenthesized_expression", "attribute_group", "anonymous_function_use_clause", "namespace_use_group":
			nested = n.Child(0).EndPosition().Row < n.Child(count-1).StartPosition().Row
		case "member_call_expression", "member_access_expression", "nullsafe_member_call_expression", "nullsafe_member_access_expression", "scoped_call_expression", "binary_expression", "conditional_expression", "assignment_expression", "return_statement", "array_element_initializer":
			continuation = true
		}
		extra := 0
		for i := uint(0); i < count; i++ {
			c := n.Child(i)
			if int(c.StartByte()) >= end {
				break
			}
			if kind == "case_statement" || kind == "default_statement" {
				if c.Kind() == ":" {
					extra = 1
					walk(c, kind, depth, false)
					continue
				}
			}
			if continuation && !continued && i > 0 && c.StartPosition().Row > n.Child(i-1).EndPosition().Row {
				extra = 1
			}
			if int(c.EndByte()) <= scan {
				continue
			}
			level := depth + extra
			if nested && i > 0 && i+1 < count && (formatBlock(kind) || c.StartPosition().Row > n.StartPosition().Row) {
				level++
			}
			if (kind == "if_statement" || kind == "else_clause" || kind == "else_if_clause" || kind == "while_statement" || kind == "for_statement" || kind == "foreach_statement") && c.Kind() != "compound_statement" && fieldEqual(n, "body", c) {
				level++
			}
			walk(c, kind, level, continuation && (continued || extra > 0))
		}
	}
	walk(v.Root, "", 0, false)
	if ctx.Err() != nil {
		return nil
	}
	if selection == nil && prev.kind != "" && prev.kind != "php_end_tag" && prev.kind != "php_tag" {
		tail := v.Src[prev.end:]
		if len(bytes.Trim(tail, " \r\n\t")) == 0 {
			switch {
			case opt.TrimFinalNewlines && bytes.Contains(tail, []byte("\n")):
				edit(prev.end, end, eol)
			case opt.InsertFinalNewline && !bytes.HasSuffix(tail, []byte("\n")):
				edit(prev.end, end, eol)
			case opt.TrimTrailingWhitespace:
				edit(prev.end, end, strings.Repeat(eol, bytes.Count(tail, []byte("\n"))))
			}
		}
	}
	// A large batch of edits would force the client to send thousands of
	// successive document changes. Keep the untouched prefix and suffix.
	if len(gaps) > 128 {
		var buf strings.Builder
		first := gaps[0].start
		last := first
		for _, g := range gaps {
			buf.Write(v.Src[last:g.start])
			buf.WriteString(g.text)
			last = g.end
		}
		return []lsp.TextEdit{editBytes(v, uint(first), uint(last), buf.String())}
	}
	var edits []lsp.TextEdit
	for _, g := range gaps {
		edits = append(edits, editBytes(v, uint(g.start), uint(g.end), g.text))
	}
	return edits
}

func formatBlock(kind string) bool {
	switch kind {
	case "compound_statement", "declaration_list", "enum_declaration_list", "switch_block", "match_block", "use_list":
		return true
	}
	return false
}

func formatBreak(a, b formatToken) bool {
	if b.kind == "comment" {
		return false
	}
	if b.named {
		return true
	}
	if a.block && a.kind == "{" {
		return b.kind != "}"
	}
	if b.block && b.kind == "}" {
		return true
	}
	if a.kind == ";" {
		return a.parent != "for_statement" && b.kind != "php_end_tag"
	}
	if a.kind == "," && a.parent == "match_block" {
		return true
	}
	if a.kind == ":" && (a.parent == "case_statement" || a.parent == "default_statement") {
		return true
	}
	if a.block && a.kind == "}" {
		switch b.kind {
		case "else", "elseif", "catch", "finally", ";", ",", ")", "]", "->", "?->", "::", "(":
			return false
		case "while":
			return b.parent != "do_statement"
		}
		return a.parent != "match_block"
	}
	return false
}

func formatGap(a, b formatToken) string {
	x, y := a.kind, b.kind
	if x == "php_tag" || y == "php_end_tag" || x == "comment" || y == "comment" {
		return " "
	}
	if x == "{" && y == "}" {
		return ""
	}
	if a.block && x == "{" || b.block && y == "}" {
		return " "
	}
	if (x == "unset" || x == "declare") && y == "(" || x == "=" && a.parent == "declare_directive" || y == "=" && b.parent == "declare_directive" {
		return ""
	}
	switch y {
	case ",", ";", ")", "]", "->", "?->", "::", "\\":
		return ""
	case ":":
		if b.parent != "conditional_expression" || x == "?" {
			return ""
		}
	case "[":
		if b.parent == "subscript_expression" {
			return ""
		}
	case "(":
		if b.parent == "arguments" || b.parent == "formal_parameters" && x != "function" || b.parent == "array_creation_expression" || b.parent == "list_literal" {
			return ""
		}
	case "++", "--":
		if b.parent == "update_expression" && (x == "variable_name" || x == "name" || x == "]" || x == ")") {
			return ""
		}
	case "}":
		if !b.block {
			return ""
		}
	}
	switch x {
	case "(", "[", "#[", "->", "?->", "::", "\\", "...", "@", "$", "!", "~":
		return ""
	case "{":
		if !a.block {
			return ""
		}
	case "&":
		if a.parent == "reference_modifier" || a.parent == "by_ref" || a.parent == "reference_assignment_expression" {
			return ""
		}
	case "++", "--":
		if y == "variable_name" || y == "name" {
			return ""
		}
	case "+", "-":
		if a.parent == "unary_op_expression" && y != x && y != x+x {
			return ""
		}
	}
	if a.parent == "optional_type" && x == "?" {
		return ""
	}
	if x == "|" && a.parent == "union_type" || y == "|" && b.parent == "union_type" || x == "&" && a.parent == "intersection_type" || y == "&" && b.parent == "intersection_type" {
		return ""
	}
	return " "
}

func formatNewline(v document.View, start int, unit string) []lsp.TextEdit {
	if start == 0 || v.Src[start-1] != '\n' {
		return nil
	}
	end := start
	for end < len(v.Src) && (v.Src[end] == ' ' || v.Src[end] == '\t') {
		end++
	}
	if end < len(v.Src) && v.Src[end] != '\r' && v.Src[end] != '\n' {
		return nil
	}
	before := bytes.TrimRight(v.Src[:start], " \t\r\n")
	if len(before) == 0 {
		return nil
	}
	off := uint(len(before) - 1)
	base := indentAt(v, off)
	for n := v.Root.NamedDescendantForByteRange(off, off+1); n != nil; n = n.Parent() {
		switch n.Kind() {
		case "heredoc", "nowdoc", "string", "encapsed_string", "shell_command_expression", "comment":
			return nil
		}
	}
	switch before[off] {
	case '{', '[', '(':
		base += unit
	}
	if string(v.Src[start:end]) == base {
		return nil
	}
	return []lsp.TextEdit{editBytes(v, uint(start), uint(end), base)}
}
