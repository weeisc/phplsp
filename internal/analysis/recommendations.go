package analysis

import (
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/weeisc/phplsp/internal/index"
	"github.com/weeisc/phplsp/internal/lsp"
	tree_sitter "github.com/tree-sitter/go-tree-sitter"
)

// Use the same order in the protocol response and in clients sorting by sortText.
func sortCompletions(items []lsp.CompletionItem, prefix string) {
	for i := range items {
		item := &items[i]
		if strings.EqualFold(item.Label, prefix) {
			item.SortText = "0" + item.SortText
		} else {
			item.SortText = "1" + item.SortText
		}
	}
	sort.Slice(items, func(i, j int) bool {
		a, b := items[i], items[j]
		if a.SortText != b.SortText {
			return a.SortText < b.SortText
		}
		if a.Label != b.Label {
			return a.Label < b.Label
		}
		return a.Detail < b.Detail
	})
}

func memberRank(sym *index.Symbol, receiver, group string) string {
	owner, _, _ := strings.Cut(receiver, "<")
	rank := "1"
	switch {
	case sym.HasDeprecated || strings.Contains(sym.Doc, "@deprecated"):
		rank = "5"
	case strings.HasPrefix(sym.Name, "__"):
		rank = "4"
	case sym.Virtual:
		rank = "3"
	case !strings.EqualFold(owner, sym.Container):
		rank = "2"
	}
	return rank + group + "_" + strings.ToLower(sym.Name)
}

// Leave existing arguments untouched when completing a name in a call.
func callInsertion(it *lsp.CompletionItem, params []index.ParamInfo, hasParen bool) {
	if hasParen {
		it.InsertText = it.Label
		return
	}
	if len(params) == 0 {
		it.InsertText = it.Label + "()"
		return
	}
	it.InsertTextFormat = lsp.InsertTextSnippet
	it.InsertText = it.Label + "($1)"
	var slots []string
	for _, p := range params {
		if p.Optional || p.Variadic {
			break
		}
		if p.Name == "" || strings.ContainsAny(p.Name, "$}{\\") {
			return
		}
		slots = append(slots, "${"+strconv.Itoa(len(slots)+1)+":\\$"+p.Name+"}")
	}
	if len(slots) > 1 {
		it.InsertText = it.Label + "(" + strings.Join(slots, ", ") + ")$0"
	}
}

func inCompletionLiteral(root *tree_sitter.Node, off int) bool {
	if off == 0 {
		return false
	}
	for n := root.NamedDescendantForByteRange(uint(off-1), uint(off)); n != nil; n = n.Parent() {
		switch n.Kind() {
		case "comment", "string", "encapsed_string", "heredoc", "nowdoc", "text":
			return true
		case "variable_name", "member_access_expression", "nullsafe_member_access_expression":
			return false
		}
	}
	return false
}

func completeLocalVariables(node *tree_sitter.Node, src []byte, prefix string, before uint) []lsp.CompletionItem {
	items := []lsp.CompletionItem{}
	fn := findEnclosingCallable(node)
	if fn == nil {
		return items
	}
	lower := strings.ToLower(prefix)
	for n := fn; n != nil; n = n.Parent() {
		if !isCallable(n) {
			continue
		}
		if n.Kind() == "function_definition" || findFirstNamedChild(n, "static_modifier") != nil {
			break
		}
		if n.Kind() == "method_declaration" {
			if strings.HasPrefix("this", lower) {
				items = append(items, lsp.CompletionItem{Label: "this", Kind: lsp.CompletionVariable, Detail: "$this", SortText: "0_this"})
			}
			break
		}
	}
	last := map[string]uint{}
	var walk func(*tree_sitter.Node)
	walk = func(n *tree_sitter.Node) {
		if n.StartByte() >= before || n.Id() != fn.Id() && isCallable(n) {
			return
		}
		if n.Kind() == "variable_name" {
			name := strings.TrimPrefix(n.Utf8Text(src), "$")
			if name != "" && name != "this" && strings.HasPrefix(strings.ToLower(name), lower) {
				last[name] = n.StartByte()
			}
			return
		}
		for i := uint(0); i < n.NamedChildCount(); i++ {
			c := n.NamedChild(i)
			if c.StartByte() >= before {
				break
			}
			walk(c)
		}
	}
	walk(fn)
	for name, at := range last {
		items = append(items, lsp.CompletionItem{Label: name, Kind: lsp.CompletionVariable, Detail: "$" + name, SortText: fmt.Sprintf("1_%010d_%s", before-at, name)})
	}
	sortCompletions(items, prefix)
	return items
}
