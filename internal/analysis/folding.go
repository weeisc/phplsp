package analysis

import (
	"context"
	"sort"
	"strings"

	tree_sitter "github.com/tree-sitter/go-tree-sitter"
	"github.com/weeisc/phplsp/internal/document"
	"github.com/weeisc/phplsp/internal/lsp"
)

func FoldingRanges(ctx context.Context, v document.View, limit int) []lsp.FoldingRange {
	out := []lsp.FoldingRange{}
	if v.Root == nil {
		return out
	}
	byStart := map[uint32]lsp.FoldingRange{}
	add := func(a, b uint32, kind string) {
		if b > a && byStart[a].EndLine < b {
			byStart[a] = lsp.FoldingRange{StartLine: a, EndLine: b, Kind: kind}
		}
	}
	var regions []uint32
	var walk func(*tree_sitter.Node, string, uint32, uint32)
	walk = func(n *tree_sitter.Node, kind string, start, end uint32) {
		if ctx.Err() != nil {
			return
		}
		switch kind {
		case "comment":
			text := strings.ToLower(strings.TrimSpace(strings.TrimLeft(n.Utf8Text(v.Src), "/# ")))
			switch {
			case strings.HasPrefix(text, "region"):
				regions = append(regions, start)
			case strings.HasPrefix(text, "endregion") && len(regions) > 0:
				i := len(regions) - 1
				add(regions[i], end, "region")
				regions = regions[:i]
			default:
				add(start, end, "comment")
			}
			return
		case "declaration_list", "compound_statement", "enum_declaration_list", "switch_block", "match_block", "array_creation_expression", "arguments", "formal_parameters", "heredoc", "nowdoc", "use_list", "namespace_use_group":
			if last := n.ChildCount(); last > 0 {
				if close := n.Child(last - 1).Kind(); close == "}" || close == "]" || close == ")" {
					end--
				}
			}
			add(start, end, "")
		}
		var first, prev uint32
		var group string
		flush := func() {
			if group != "" {
				add(first, prev, group)
			}
			group = ""
		}
		for i, count := uint(0), n.NamedChildCount(); i < count; i++ {
			c := n.NamedChild(i)
			a, b := uint32(c.StartPosition().Row), uint32(c.EndPosition().Row)
			k := c.Kind()
			if a == b && k != "comment" && k != "namespace_use_declaration" {
				flush()
				continue
			}
			kind := ""
			if k == "namespace_use_declaration" {
				kind = "imports"
			}
			if k == "comment" && a == b && (strings.HasPrefix(c.Utf8Text(v.Src), "//") || strings.HasPrefix(c.Utf8Text(v.Src), "#")) && !strings.Contains(strings.ToLower(c.Utf8Text(v.Src)), "region") {
				kind = "comment"
			}
			if kind != group || a > prev+1 {
				flush()
				first = a
				group = kind
			}
			prev = b
			if b > a || k == "comment" {
				walk(c, k, a, b)
			}
		}
		flush()
	}
	walk(v.Root, "program", 0, uint32(v.Lines.LineCount()))
	for _, r := range byStart {
		out = append(out, r)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].StartLine < out[j].StartLine })
	if limit > 0 && len(out) > limit {
		return out[:limit]
	}
	return out
}
