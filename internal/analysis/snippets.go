package analysis

import (
	"strings"

	"github.com/weeisc/phplsp/internal/lsp"
	tree_sitter "github.com/tree-sitter/go-tree-sitter"
)

// The editor indents multiline snippets relative to the insertion point.
var statementSnippets = map[string]string{
	"if":    "if (${1:\\$condition}) {\n\t$0\n}",
	"while": "while (${1:\\$condition}) {\n\t$0\n}",
	"for": `for (\$${1:i} = 0; \$$1 < ${2:10}; \$$1++) {
	$0
}`,
	"try": `try {
	${1}
} catch (\\Throwable \$e) {
	$0
}`,
	"switch": `switch (${1:\$value}) {
	case ${2:1}:
		$0
		break;
}`,
}

// Use the most recent candidate, excluding parameters known to be scalar.
func foreachSource(node *tree_sitter.Node, src []byte, start uint) string {
	known := make(map[string]bool)
	if fn := findEnclosingCallable(node); fn != nil {
		if params := fn.ChildByFieldName("parameters"); params != nil {
			for i := uint(0); i < params.NamedChildCount(); i++ {
				param := params.NamedChild(i)
				typ, variable := param.ChildByFieldName("type"), param.ChildByFieldName("name")
				if typ == nil || variable == nil {
					continue
				}
				raw := strings.TrimPrefix(strings.ToLower(typ.Utf8Text(src)), "?")
				if raw == "mixed" || raw == "object" {
					continue
				}
				key := strings.TrimPrefix(variable.Utf8Text(src), "$")
				known[key] = raw == "array" || raw == "iterable" || raw == "collection" || strings.HasSuffix(raw, "\\collection")
			}
		}
	}
	for _, item := range completeLocalVariables(node, src, "", start) {
		if iterable, typed := known[item.Label]; typed {
			if iterable {
				return item.Label
			}
			continue
		}
		lower := strings.ToLower(item.Label)
		plural := strings.HasSuffix(lower, "s") && !strings.HasSuffix(lower, "us") && !strings.HasSuffix(lower, "ss")
		if lower != "this" && (plural || strings.HasSuffix(lower, "list") || lower == "data") {
			return item.Label
		}
	}
	return "items"
}

func foreachSnippet(node *tree_sitter.Node, src []byte, start uint) string {
	name := foreachSource(node, src, start)
	singular := strings.TrimSuffix(name, "s")
	switch {
	case strings.HasSuffix(name, "ies"):
		singular = strings.TrimSuffix(name, "ies") + "y"
	case strings.HasSuffix(name, "statuses") || strings.HasSuffix(name, "Statuses") || strings.HasSuffix(name, "sses") || strings.HasSuffix(name, "xes"):
		singular = strings.TrimSuffix(name, "es")
	case strings.HasSuffix(name, "List"):
		singular = strings.TrimSuffix(name, "List")
	}
	if singular == name || singular == "" {
		singular = "item"
	}
	return `foreach (${1:\$` + name + `} as ${2:\$` + singular + `}) {
	$0
}`
}

func keywordSnippet(kw, prefix, before string, node *tree_sitter.Node, src []byte) string {
	if len(prefix) == 0 {
		return ""
	}
	start := len(before) - len(prefix)
	line := before[strings.LastIndexByte(before[:start], '\n')+1 : start]
	line = strings.TrimSpace(line)
	if kw == "fn" || kw == "match" {
		if line != "return" && !strings.HasSuffix(line, "=") && !strings.HasSuffix(line, "(") && !strings.HasSuffix(line, ",") {
			return ""
		}
		if kw == "fn" {
			return `fn (${1:\$item}) => ${2:\$item}$0`
		}
		return `match (${1:\$value}) {
	${2:1} => ${3:true},
	default => ${4:false},
}$0`
	}
	if line != "" {
		return ""
	}
	for n := node; n != nil; n = n.Parent() {
		switch n.Kind() {
		case "declaration_list":
			if kw == "function" {
				if n.Parent().Kind() == "interface_declaration" {
					return "public function ${1:name}($2): ${3:void};$0"
				}
				return "public function ${1:name}($2): ${3:void}\n{\n\t$0\n}"
			}
			return ""
		case "compound_statement", "program":
			switch kw {
			case "foreach":
				return foreachSnippet(node, src, uint(start))
			case "function":
				if n.Kind() == "program" {
					return "function ${1:name}($2): ${3:void}\n{\n\t$0\n}"
				}
			default:
				return statementSnippets[kw]
			}
			return ""
		}
	}
	return ""
}

func makeSnippet(it *lsp.CompletionItem, body string) {
	it.Kind = lsp.CompletionSnippet
	it.InsertTextFormat = lsp.InsertTextSnippet
	it.InsertText = body
	it.SortText = "0_" + it.Label
}
