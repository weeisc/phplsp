package analysis

import (
	"strings"

	tree_sitter "github.com/tree-sitter/go-tree-sitter"

	"github.com/weeisc/phplsp/internal/document"
	"github.com/weeisc/phplsp/internal/index"
)

// DirectDependencies only collects class names. Resolution and disk reads
// belong to the scanner, never to the editor's didOpen/didChange handler.
func DirectDependencies(v document.View) []string {
	var names []string
	seen := map[string]bool{}
	add := func(name string) {
		if name != "" && !seen[name] {
			seen[name] = true
			names = append(names, name)
		}
	}
	sc := index.NewFileScope()
	collectImports := func() {
		for _, name := range sc.ClassImports {
			add(name)
		}
	}
	var visit func(*tree_sitter.Node)
	visit = func(n *tree_sitter.Node) {
		switch n.Kind() {
		case "namespace_definition":
			collectImports()
			sc = index.NewFileScope()
			if name := n.ChildByFieldName("name"); name != nil {
				sc.Namespace = name.Utf8Text(v.Src)
			}
		case "namespace_use_declaration":
			sc.AddImports(n, v.Src)
			return
		case "qualified_name", "name":
			if nameUseKind(n) == "class" {
				raw := n.Utf8Text(v.Src)
				switch strings.ToLower(raw) {
				case "self", "static", "parent":
					return
				}
				add(sc.ResolveClass(raw))
			}
			return
		}
		for i := uint(0); i < n.NamedChildCount(); i++ {
			visit(n.NamedChild(i))
		}
	}
	visit(v.Root)
	collectImports()
	return names
}
