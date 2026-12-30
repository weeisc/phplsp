package analysis

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	tree_sitter "github.com/tree-sitter/go-tree-sitter"

	"github.com/weeisc/phplsp/internal/config"
	"github.com/weeisc/phplsp/internal/document"
	"github.com/weeisc/phplsp/internal/index"
	"github.com/weeisc/phplsp/internal/lsp"
)

var identifier = regexp.MustCompile(`^[a-zA-Z_\x{80}-\x{10ffff}][a-zA-Z_0-9\x{80}-\x{10ffff}]*$`)

func editableURI(uri, root string) bool {
	path, ok := config.URIToPath(uri)
	if !ok {
		return false
	}
	if root != "" {
		rel, err := filepath.Rel(root, path)
		if err != nil || !filepath.IsLocal(rel) {
			return false
		}
		path = rel
	}
	for _, part := range strings.Split(filepath.ToSlash(path), "/") {
		if strings.EqualFold(part, "vendor") || strings.EqualFold(part, "node_modules") {
			return false
		}
	}
	return true
}

func bareRange(v document.View, node *tree_sitter.Node) lsp.Range {
	start := node.StartByte()
	if strings.HasPrefix(node.Utf8Text(v.Src), "$") {
		start++
	}
	return v.Lines.RangeFromBytes(start, node.EndByte(), v.Encoding)
}

func renameableName(v document.View, n *tree_sitter.Node, sym *index.Symbol) bool {
	if n.Kind() != "name" || !strings.EqualFold(n.Utf8Text(v.Src), strings.TrimPrefix(sym.Name, "$")) {
		return false
	}
	parent := n.Parent()
	if parent == nil || parent.Kind() == "namespace_name" || parent.Kind() == "namespace_definition" {
		return false
	}
	if clause := findAncestorKind(n, "namespace_use_clause"); clause != nil {
		return !fieldEqual(clause, "alias", n)
	}
	switch sym.Kind {
	case lsp.SymbolClass, lsp.SymbolEnum, lsp.SymbolInterface:
		if parent.Kind() == "qualified_name" {
			return nameUseKind(parent) == "class"
		}
		switch parent.Kind() {
		case "class_declaration", "interface_declaration", "trait_declaration", "enum_declaration":
			return fieldEqual(parent, "name", n)
		}
		return nameUseKind(n) == "class"
	case lsp.SymbolConstant:
		if parent.Kind() == "qualified_name" {
			return nameUseKind(parent) == "const"
		}
		return parent.Kind() == "const_element" || parent.Kind() == "class_constant_access_expression" || nameUseKind(n) == "const"
	}
	return true
}

func PrepareRename(v document.View, idx *index.Index, pos lsp.Position, root string) *lsp.PrepareRenameResult {
	if !editableURI(v.URI, root) {
		return nil
	}
	n := nodeAtOffset(v.Root, uint(v.Lines.OffsetFromPosition(pos, v.Encoding)))
	if n == nil {
		return nil
	}
	sym, local := resolveAtPosition(v, idx, pos)
	if sym == nil {
		variable := findAncestorKind(n, "variable_name")
		if variable == nil || local == nil || variable.Utf8Text(v.Src) == "$this" {
			return nil
		}
		return &lsp.PrepareRenameResult{Range: bareRange(v, variable), Placeholder: strings.TrimPrefix(variable.Utf8Text(v.Src), "$")}
	}
	if sym.Virtual || sym.IsBuiltin || !editableURI(sym.URI, root) || sym.Kind == lsp.SymbolConstructor || (sym.Kind == lsp.SymbolMethod && strings.HasPrefix(sym.Name, "__")) {
		return nil
	}
	if n.Kind() == "variable_name" {
		n = n.NamedChild(0)
	}
	if n == nil || !renameableName(v, n, sym) {
		return nil
	}
	return &lsp.PrepareRenameResult{Range: bareRange(v, n), Placeholder: strings.TrimPrefix(sym.Name, "$")}
}

type renamePlan struct {
	root, oldName, newName, problem string
	parameter                       *index.Symbol
	targets                         map[string]*index.Symbol
}

func (r *renamePlan) accept(v document.View, n *tree_sitter.Node, sym *index.Symbol, idx *index.Index, alias bool) bool {
	if r.parameter != nil && n.Utf8Text(v.Src) == r.oldName {
		if arg := n.Parent(); arg != nil && arg.Kind() == "argument" && fieldEqual(arg, "name", n) {
			call := arg.Parent().Parent()
			if call == nil {
				return false
			}
			sc := index.ParseFileScope(v.Root, v.Src, call.StartByte())
			called := resolveCallSymbol(call, v.Src, sc, enclosingClassFQN(call, v.Src, sc), idx)
			return called != nil && called.Kind == r.parameter.Kind && called.FQN == r.parameter.FQN
		}
	}
	if sym == nil {
		return false
	}
	target := r.targets[sym.FQN]
	if target == nil || target.Kind != sym.Kind || !renameableName(v, n, sym) {
		return false
	}
	if strings.Contains(sym.FQN, "::") {
		return true
	}
	clause := findAncestorKind(n, "namespace_use_clause")
	if clause == nil {
		if n.Parent().Kind() == "qualified_name" {
			return true
		}
		if alias {
			return false
		}
	} else if clause.ChildByFieldName("alias") != nil {
		return true
	}
	// A later use statement can conflict even if the imported name is unused.
	off := n.StartByte()
	if clause != nil {
		decl := findAncestorKind(clause, "namespace_use_declaration")
		off = decl.Parent().EndByte()
		for next := decl.NextNamedSibling(); next != nil; next = next.NextNamedSibling() {
			if next.Kind() == "namespace_definition" {
				off = next.StartByte() - 1
				break
			}
		}
	}
	scope := index.ParseFileScope(v.Root, v.Src, off)
	name := strings.ToLower(r.newName)
	local := scope.Namespace + "\\" + r.newName
	var other *index.Symbol
	var imported string
	switch sym.Kind {
	case lsp.SymbolFunction:
		imported = scope.FunctionImports[name]
		other = idx.FindFunction([]string{local})
	case lsp.SymbolConstant:
		imported = scope.ConstImports[r.newName]
		other = idx.FindConst([]string{local})
	default:
		imported = scope.ClassImports[name]
		if ts := idx.FindType(local); ts != nil {
			other = &ts.Symbol
		}
	}
	if imported != "" && !strings.EqualFold(imported, sym.FQN) || other != nil && other.FQN != sym.FQN {
		r.problem = "The new name conflicts with an import or declaration"
	}
	return true
}

func nameConflict(idx *index.Index, sym *index.Symbol, name string) bool {
	switch sym.Kind {
	case lsp.SymbolMethod:
		m := idx.FindMethod(sym.Container, name)
		return m != nil && m.FQN != sym.FQN
	case lsp.SymbolProperty:
		return idx.FindProperty(sym.Container, name) != nil
	case lsp.SymbolFunction:
		fn := idx.FindFunction([]string{sym.Container + "\\" + name})
		return fn != nil && fn.FQN != sym.FQN
	case lsp.SymbolConstant, lsp.SymbolEnumMember:
		if strings.Contains(sym.FQN, "::") {
			return idx.FindClassConst(sym.Container, name) != nil
		}
		return idx.FindConst([]string{sym.Container + "\\" + name}) != nil
	default:
		ts := idx.FindType(sym.Container + "\\" + name)
		return ts != nil && ts.FQN != sym.FQN
	}
}

func validName(sym *index.Symbol, name string) bool {
	if !identifier.MatchString(name) {
		return false
	}
	if sym == nil {
		return name != "this" && name != "GLOBALS"
	}
	if sym.Kind == lsp.SymbolProperty {
		return !sym.IsPromoted || name != "this"
	}
	if sym.Kind == lsp.SymbolMethod {
		return !strings.HasPrefix(name, "__")
	}
	lower := strings.ToLower(name)
	switch lower {
	case "int", "float", "bool", "iterable", "and", "or", "xor", "endif", "endfor", "endforeach", "endwhile", "endswitch", "enddeclare", "insteadof", "die", "exit", "print", "eval", "empty", "isset", "list", "unset", "__halt_compiler":
		return false
	}
	return !slices.Contains(phpKeywords, lower)
}

// Named parameters can have callers using PHP named arguments in other files.
func namedParameterOwner(scope *tree_sitter.Node, name string, src []byte) *tree_sitter.Node {
	fn := scope.ChildByFieldName("name")
	params := scope.ChildByFieldName("parameters")
	if fn != nil && params != nil {
		for i := uint(0); i < params.NamedChildCount(); i++ {
			p := params.NamedChild(i)
			if pn := p.ChildByFieldName("name"); pn != nil && pn.Utf8Text(src) == name {
				return fn
			}
		}
	}
	return nil
}

func IsLocalRename(v document.View, pos lsp.Position) bool {
	n := nodeAtOffset(v.Root, uint(v.Lines.OffsetFromPosition(pos, v.Encoding)))
	variable := findAncestorKind(n, "variable_name")
	if variable == nil || variable.Parent() == nil {
		return false
	}
	switch variable.Parent().Kind() {
	case "property_element", "property_promotion_parameter", "scoped_property_access_expression":
		return false
	}
	name := variable.Utf8Text(v.Src)
	if name == "$this" {
		return false
	}
	scope := variableScope(variable, name, v.Src)
	return scope == nil || namedParameterOwner(scope, name, v.Src) == nil
}

func Rename(ctx context.Context, v document.View, idx *index.Index, pos lsp.Position, newName, root string, buffers map[string][]byte) (*lsp.WorkspaceEdit, error) {
	prepared := PrepareRename(v, idx, pos, root)
	if prepared == nil {
		return nil, errors.New("Cannot rename this symbol")
	}
	sym, _ := resolveAtPosition(v, idx, pos)
	if sym == nil || sym.Kind == lsp.SymbolProperty {
		newName = strings.TrimPrefix(newName, "$")
	}
	if newName == prepared.Placeholder || !validName(sym, newName) {
		return nil, errors.New("Invalid or unchanged PHP identifier")
	}
	edit := &lsp.WorkspaceEdit{Changes: make(map[string][]lsp.TextEdit)}
	add := func(uri string, rng lsp.Range) {
		edit.Changes[uri] = append(edit.Changes[uri], lsp.TextEdit{Range: rng, NewText: newName})
	}
	plan := &renamePlan{root: root, oldName: prepared.Placeholder, newName: newName, targets: map[string]*index.Symbol{}}
	if sym == nil {
		node := nodeAtOffset(v.Root, uint(v.Lines.OffsetFromPosition(pos, v.Encoding)))
		scope := variableScope(node, "$"+prepared.Placeholder, v.Src)
		if scope == nil {
			scope = v.Root
		}
		var conflict []lsp.Location
		walkVarRefs(ctx, scope, "$"+newName, "$"+prepared.Placeholder, v, &conflict)
		if len(conflict) > 0 {
			return nil, errors.New("Variable already exists in this scope")
		}
		for _, loc := range ReferencesContext(ctx, v, idx, pos, true, buffers) {
			loc.Range.Start.Character++
			add(loc.URI, loc.Range)
		}
		if fn := namedParameterOwner(scope, "$"+prepared.Placeholder, v.Src); fn != nil {
			plan.parameter, _ = resolveAtPosition(v, idx, v.Lines.PositionFromOffset(int(fn.StartByte()), v.Encoding))
		}
		if plan.parameter == nil {
			return edit, ctx.Err()
		}
	} else {
		plan.targets[sym.FQN] = sym
		if sym.IsPromoted {
			plan.parameter = idx.FindMethod(sym.Container, "__construct")
			if plan.parameter != nil {
				for _, p := range plan.parameter.Params {
					if p.Name == newName {
						return nil, errors.New("Constructor parameter already exists")
					}
				}
			}
		}
	}
	if sym != nil && sym.Kind == lsp.SymbolMethod {
		plan.targets = methodFamily(ctx, idx, sym)
	}
	for _, member := range plan.targets {
		if member.Virtual || !editableURI(member.URI, root) || member.IsBuiltin {
			return nil, errors.New("Cannot rename a dependency or built-in declaration")
		}
		if nameConflict(idx, member, newName) {
			return nil, fmt.Errorf("%s already exists in %s", newName, member.Container)
		}
	}
	locs := collectReferences(ctx, v, idx, pos, true, buffers, plan)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if plan.problem != "" {
		return nil, errors.New(plan.problem)
	}
	// Refuse partial edits if a declaration disappeared or could not be read.
	found := make(map[lsp.Location]bool)
	for _, loc := range locs {
		found[lsp.Location{URI: document.NormalizeURI(loc.URI), Range: loc.Range}] = true
		add(loc.URI, loc.Range)
	}
	for _, member := range plan.targets {
		rng := member.SelectionRange
		if member.Kind == lsp.SymbolProperty {
			rng.Start.Character++
		}
		if !found[lsp.Location{URI: document.NormalizeURI(member.URI), Range: rng}] {
			return nil, errors.New("Could not verify all declarations")
		}
	}
	return edit, nil
}
