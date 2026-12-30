package index

import (
	"strings"

	tree_sitter "github.com/tree-sitter/go-tree-sitter"
)

// FileScope tracks PHP namespace and use imports for name resolution within a file.
type FileScope struct {
	Namespace       string
	ClassAliases    map[string]string // FQN -> explicit alias with original casing
	ClassImports    map[string]string // lower alias -> FQN (no leading \)
	FunctionImports map[string]string // lower alias -> FQN
	ConstImports    map[string]string // exact alias -> FQN
}

func NewFileScope() *FileScope {
	return &FileScope{
		ClassImports:    make(map[string]string),
		FunctionImports: make(map[string]string),
		ConstImports:    make(map[string]string),
	}
}

// ParseFileScope extracts namespace and use imports active up to maxByte (or the whole file when maxByte == 0).
func ParseFileScope(root *tree_sitter.Node, src []byte, maxByte uint) *FileScope {
	sc := NewFileScope()
	if root == nil {
		return sc
	}
	walkScope(root, src, maxByte, sc)
	return sc
}

func walkScope(n *tree_sitter.Node, src []byte, maxByte uint, sc *FileScope) {
	for i := uint(0); i < n.NamedChildCount(); i++ {
		c := n.NamedChild(i)
		if c == nil {
			continue
		}
		if maxByte > 0 && c.StartByte() > maxByte {
			break
		}
		switch c.Kind() {
		case "namespace_definition":
			nameNode := c.ChildByFieldName("name")
			ns := ""
			if nameNode != nil {
				ns = trimFQN(nameNode.Utf8Text(src))
			}
			body := c.ChildByFieldName("body")
			if body == nil {
				// Semicolon namespace applies to subsequent siblings.
				sc.Namespace = ns
				sc.ClassAliases = nil
				sc.ClassImports = make(map[string]string)
				sc.FunctionImports = make(map[string]string)
				sc.ConstImports = make(map[string]string)
			} else if maxByte == 0 || (c.StartByte() <= maxByte && maxByte <= c.EndByte()) {
				sc.Namespace = ns
				sc.ClassAliases = nil
				sc.ClassImports = make(map[string]string)
				sc.FunctionImports = make(map[string]string)
				sc.ConstImports = make(map[string]string)
				walkScope(body, src, maxByte, sc)
			}
		case "namespace_use_declaration":
			sc.AddImports(c, src)
		}
	}
}

// ImportKind handles both grouped imports and plain comma lists. In the
// latter tree-sitter attaches the shared keyword to the first clause.
func ImportKind(decl, clause *tree_sitter.Node) string {
	for _, n := range []*tree_sitter.Node{clause, decl} {
		for i := uint(0); i < n.ChildCount(); i++ {
			c := n.Child(i)
			switch c.Kind() {
			case "function", "const":
				return c.Kind()
			case "namespace_use_clause":
				if keyword := c.Child(0); keyword != nil && (keyword.Kind() == "function" || keyword.Kind() == "const") {
					return keyword.Kind()
				}
				return "class"
			}
		}
	}
	return "class"
}

// AddImports registers a namespace_use_declaration in the current scope.
func (sc *FileScope) AddImports(n *tree_sitter.Node, src []byte) {
	prefix := ""
	var group *tree_sitter.Node
	for i := uint(0); i < n.NamedChildCount(); i++ {
		c := n.NamedChild(i)
		if c == nil {
			continue
		}
		switch c.Kind() {
		case "namespace_name":
			prefix = trimFQN(c.Utf8Text(src))
		case "namespace_use_group":
			group = c
		case "namespace_use_clause":
			registerUseClause(c, src, prefix, ImportKind(n, c), sc)
		}
	}
	if group != nil {
		for i := uint(0); i < group.NamedChildCount(); i++ {
			c := group.NamedChild(i)
			if c != nil && c.Kind() == "namespace_use_clause" {
				registerUseClause(c, src, prefix, ImportKind(n, c), sc)
			}
		}
	}
}

func registerUseClause(clause *tree_sitter.Node, src []byte, prefix, clauseKind string, sc *FileScope) {
	if clause.NamedChildCount() == 0 {
		return
	}
	nameNode := clause.NamedChild(0)
	rawName := trimFQN(nameNode.Utf8Text(src))
	if rawName == "" {
		return
	}

	fqn := rawName
	if prefix != "" {
		fqn = prefix + `\` + rawName
	}

	alias := shortName(fqn)
	if aliasNode := clause.ChildByFieldName("alias"); aliasNode != nil {
		if a := strings.TrimSpace(aliasNode.Utf8Text(src)); a != "" {
			alias = a
		}
	}

	switch clauseKind {
	case "function":
		sc.FunctionImports[strings.ToLower(alias)] = fqn
	case "const":
		sc.ConstImports[alias] = fqn
	default:
		if alias != shortName(fqn) {
			if sc.ClassAliases == nil {
				sc.ClassAliases = map[string]string{}
			}
			sc.ClassAliases[fqn] = alias
		}
		sc.ClassImports[strings.ToLower(alias)] = fqn
	}
}

// ResolveClass resolves a class/interface/trait/enum name against use imports and current namespace.
func (sc *FileScope) ResolveClass(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if strings.HasPrefix(raw, `\`) {
		return trimFQN(raw)
	}
	parts := strings.SplitN(raw, `\`, 2)
	if imported, ok := sc.ClassImports[strings.ToLower(parts[0])]; ok {
		if len(parts) == 2 {
			return imported + `\` + parts[1]
		}
		return imported
	}
	if sc.Namespace != "" {
		return sc.Namespace + `\` + raw
	}
	return raw
}

// ResolveFunctionCandidates returns candidate FQNs in PHP resolution order.
func (sc *FileScope) ResolveFunctionCandidates(raw string) []string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	if strings.HasPrefix(raw, `\`) {
		return []string{trimFQN(raw)}
	}
	if strings.Contains(raw, `\`) {
		return []string{sc.ResolveClass(raw)}
	}
	if imported, ok := sc.FunctionImports[strings.ToLower(raw)]; ok {
		return []string{imported}
	}
	if sc.Namespace != "" {
		return []string{sc.Namespace + `\` + raw, raw}
	}
	return []string{raw}
}

// ResolveConstCandidates returns candidate FQNs for a global constant reference.
func (sc *FileScope) ResolveConstCandidates(raw string) []string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	if strings.HasPrefix(raw, `\`) {
		return []string{trimFQN(raw)}
	}
	if strings.Contains(raw, `\`) {
		return []string{sc.ResolveClass(raw)}
	}
	if imported, ok := sc.ConstImports[raw]; ok {
		return []string{imported}
	}
	if sc.Namespace != "" {
		return []string{sc.Namespace + `\` + raw, raw}
	}
	return []string{raw}
}

func trimFQN(s string) string {
	return strings.Trim(strings.TrimSpace(s), `\`)
}

func shortName(fqn string) string {
	if i := strings.LastIndexByte(fqn, '\\'); i >= 0 {
		return fqn[i+1:]
	}
	return fqn
}
