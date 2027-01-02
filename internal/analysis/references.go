package analysis

import (
	"context"
	"os"
	"regexp"
	"strings"

	tree_sitter "github.com/tree-sitter/go-tree-sitter"
	tree_sitter_php "github.com/tree-sitter/tree-sitter-php/bindings/go"

	"github.com/weeisc/phplsp/internal/config"
	"github.com/weeisc/phplsp/internal/document"
	"github.com/weeisc/phplsp/internal/index"
	"github.com/weeisc/phplsp/internal/lsp"
)

// References finds all references to the symbol under pos across open & indexed workspace files.
// openBufs optionally supplies live in-memory contents keyed by normalized URI to avoid re-locking the manager.
func References(v document.View, idx *index.Index, pos lsp.Position, includeDecl bool, openBufs map[string][]byte) []lsp.Location {
	return ReferencesContext(context.Background(), v, idx, pos, includeDecl, openBufs)
}

func ReferencesContext(ctx context.Context, v document.View, idx *index.Index, pos lsp.Position, includeDecl bool, openBufs map[string][]byte) []lsp.Location {
	if idx != nil && ctx.Err() == nil {
		if key, ok := idx.LaravelKeyAt(v.URI, pos); ok {
			return idx.LaravelLocations(key, includeDecl, true)
		}
	}
	return collectReferences(ctx, v, idx, pos, includeDecl, openBufs, nil)
}

func referenceDefinitions(sym *index.Symbol) []lsp.Location {
	if len(sym.Definitions) > 0 {
		return sym.Definitions
	}
	return []lsp.Location{{URI: sym.URI, Range: sym.SelectionRange}}
}

// A union call can resolve to several distinct declarations. Match any
// shared declaration, without treating unrelated same-name methods as uses.
func referencesSymbol(target, resolved *index.Symbol) bool {
	if resolved == nil || target.Kind != resolved.Kind {
		return false
	}
	if target.FQN == resolved.FQN {
		return true
	}
	if len(target.Definitions) == 0 && len(resolved.Definitions) == 0 {
		return false
	}
	for _, a := range referenceDefinitions(target) {
		for _, b := range referenceDefinitions(resolved) {
			if a.URI != "" && a.Range == b.Range && document.NormalizeURI(a.URI) == document.NormalizeURI(b.URI) {
				return true
			}
		}
	}
	return false
}

func collectReferences(ctx context.Context, v document.View, idx *index.Index, pos lsp.Position, includeDecl bool, openBufs map[string][]byte, rename *renamePlan) []lsp.Location {
	out := make([]lsp.Location, 0)
	if ctx.Err() != nil || v.Root == nil || idx == nil {
		return out
	}

	off := v.Lines.OffsetFromPosition(pos, v.Encoding)
	node := nodeAtOffset(v.Root, uint(off))
	if node == nil {
		return out
	}

	sym, local := resolveAtPosition(v, idx, pos)
	// Local variables stay scoped to the enclosing callable in the current file.
	if varNode := findAncestorKind(node, "variable_name"); varNode != nil && sym == nil && rename == nil {
		varName := varNode.Utf8Text(v.Src)
		if varName != "$this" {
			scope := variableScope(varNode, varName, v.Src)
			if scope == nil {
				scope = v.Root
			}
			walkVarRefs(ctx, scope, varName, varName, v, &out)
			if !includeDecl && local != nil {
				for i, loc := range out {
					if loc.Range == local.Range {
						out = append(out[:i], out[i+1:]...)
						break
					}
				}
			}
			return out
		}
	}

	if sym == nil && rename != nil && rename.parameter != nil {
		sym = &index.Symbol{Kind: lsp.SymbolVariable, Name: rename.oldName}
	}
	if sym == nil {
		return out
	}

	targetName := strings.TrimPrefix(sym.Name, "$")
	importKind := "class"
	switch sym.Kind {
	case lsp.SymbolFunction:
		importKind = "function"
	case lsp.SymbolConstant:
		importKind = "const"
	}
	seen := make(map[lsp.Location]bool)
	add := func(loc lsp.Location) {
		key := loc
		key.URI = document.NormalizeURI(loc.URI)
		if !seen[key] {
			seen[key] = true
			out = append(out, loc)
		}
	}
	if rename == nil {
		for _, decl := range referenceDefinitions(sym) {
			if decl.URI == "" {
				continue
			}
			if includeDecl {
				add(decl)
			} else {
				decl.URI = document.NormalizeURI(decl.URI)
				seen[decl] = true
			}
		}
	}
	var methodName *regexp.Regexp
	if sym.Kind == lsp.SymbolMethod && rename == nil {
		methodName, _ = regexp.Compile("(?i)" + regexp.QuoteMeta(targetName))
	}
	invoke := methodName != nil && strings.EqualFold(targetName, "__invoke")
	scanView := func(fv document.View) {
		// Use the same resolver as Go to Definition for literal actions and
		// PHPDoc. These extra sites must never become automatic rename edits.
		checkSite := func(start, end int) {
			rng := fv.Lines.RangeFromBytes(uint(start), uint(end), fv.Encoding)
			resolved, _ := resolveAtPosition(fv, idx, rng.Start)
			if referencesSymbol(sym, resolved) {
				add(lsp.Location{URI: fv.URI, Range: rng})
			}
		}
		aliases := make(map[string]bool)
		candidate := func(text string) bool {
			return strings.EqualFold(text, targetName) || aliases[importKey(importKind, text)]
		}
		var walk func(n *tree_sitter.Node)
		walk = func(n *tree_sitter.Node) {
			if ctx.Err() != nil {
				return
			}
			if n.Kind() == "namespace_definition" {
				clear(aliases)
			}
			if n.Kind() == "namespace_use_clause" {
				// Only collect candidate spellings here. Resolving every use
				// would trigger unrelated Composer loads during a search.
				if alias := n.ChildByFieldName("alias"); alias != nil && n.NamedChildCount() > 0 {
					imported := n.NamedChild(0).Utf8Text(fv.Src)
					if strings.EqualFold(imported[strings.LastIndexByte(imported, '\\')+1:], targetName) {
						decl := findAncestorKind(n, "namespace_use_declaration")
						if decl != nil && index.ImportKind(decl, n) == importKind {
							aliases[importKey(importKind, alias.Utf8Text(fv.Src))] = true
						}
					}
				}
			}
			if rename == nil {
				switch n.Kind() {
				case "comment":
					if !strings.HasPrefix(n.Utf8Text(fv.Src), "/*") {
						return
					}
					raw := fv.Src[n.StartByte():n.EndByte()]
					for _, span := range docName.FindAllIndex(raw, -1) {
						name := shortSymbol(string(raw[span[0]:span[1]]))
						if name != "" && candidate(name) {
							end := int(n.StartByte()) + span[1]
							checkSite(end-len(name), end)
						}
					}
					return
				case "string", "encapsed_string":
					if !invoke && sym.Kind != lsp.SymbolClass {
						break
					}
					literal := routeString(n, fv.Src)
					if literal == "" {
						break
					}
					if invoke && (!validControllerName(literal) || routeInvokeArg(n, fv.Src) == nil) {
						return
					}
					raw := n.Utf8Text(fv.Src)
					class, _, _ := strings.Cut(raw[1:len(raw)-1], "@")
					name := shortSymbol(class)
					if name != "" && (invoke || candidate(name)) {
						end := int(n.StartByte()) + 1 + len(class)
						checkSite(end-len(name), end)
					}
					return
				}
			}
			if n.Kind() == "name" {
				txt := strings.TrimPrefix(n.Utf8Text(fv.Src), "$")
				alias := len(aliases) > 0 && aliases[importKey(importKind, txt)]
				parent := n.Parent()
				implicit := invoke && strings.EqualFold(txt, "class") && parent != nil && parent.Kind() == "class_constant_access_expression" && routeInvokeArg(parent, fv.Src) != nil
				if strings.EqualFold(txt, targetName) || alias || implicit {
					if rename == nil && parent != nil && (parent.Kind() == "namespace_name" || parent.Kind() == "namespace_use_clause" && fieldEqual(parent, "alias", n)) {
						return
					}
					p := fv.Lines.PositionFromOffset(int(n.StartByte()), fv.Encoding)
					resolved, _ := resolveAtPosition(fv, idx, p)
					matched := referencesSymbol(sym, resolved)
					if rename != nil {
						matched = rename.accept(fv, n, resolved, idx, alias)
					}
					if matched {
						if rename == nil && parent != nil && parent.Kind() == "variable_name" {
							n = parent
						}
						rng := fv.Lines.RangeFromNode(n, fv.Encoding)
						add(lsp.Location{URI: fv.URI, Range: rng})
					}
				}
				return
			}
			for i := uint(0); i < n.NamedChildCount(); i++ {
				if c := n.NamedChild(i); c != nil {
					walk(c)
				}
			}
		}
		// Probe the syntax tree only at candidate spellings. A method name
		// is not changed by importing an alias for its declaring class.
		if methodName != nil && !invoke {
			for _, hit := range methodName.FindAllIndex(fv.Src, -1) {
				if ctx.Err() != nil {
					return
				}
				n := fv.Root.NamedDescendantForByteRange(uint(hit[0]), uint(hit[1]))
				if n == nil {
					continue
				}
				if n.Kind() == "comment" || n.Kind() == "string_content" && int(n.EndByte()) == hit[1] {
					checkSite(hit[0], hit[1])
				} else if n.Kind() == "name" && int(n.StartByte()) == hit[0] && int(n.EndByte()) == hit[1] {
					walk(n)
				}
			}
			return
		}
		walk(fv.Root)
	}

	// The current document may not yet have a disk index entry.
	current := document.NormalizeURI(v.URI)
	uriSet := make(map[string]string)
	uriSet[current] = v.URI
	candidates := idx.ReferenceCandidates
	if methodName != nil {
		candidates = idx.MemberCandidates
	}
	for _, u := range candidates(targetName) {
		if ctx.Err() != nil {
			return nil
		}
		uriSet[u] = u
	}

	var parser *tree_sitter.Parser
	defer func() {
		if parser != nil {
			parser.Close()
		}
	}()

	for normURI, rawURI := range uriSet {
		if ctx.Err() != nil {
			return nil
		}
		if rename != nil && !editableURI(rawURI, rename.root) {
			continue
		}
		if normURI == current {
			scanView(v)
			continue
		}
		var data []byte
		if buf, ok := openBufs[normURI]; ok {
			data = buf
		} else {
			filePath, ok := config.URIToPath(rawURI)
			if !ok {
				continue
			}
			var err error
			data, err = os.ReadFile(filePath)
			if err != nil {
				if rename != nil {
					rename.problem = "Cannot read a reference candidate"
				}
				continue
			}
		}
		if parser == nil {
			parser = tree_sitter.NewParser()
			if err := parser.SetLanguage(tree_sitter.NewLanguage(tree_sitter_php.LanguagePHP())); err != nil {
				parser.Close()
				parser = nil
				continue
			}
		}
		tree := parser.Parse(data, nil)
		if tree == nil {
			continue
		}
		scanView(document.View{
			URI:      rawURI,
			Src:      data,
			Lines:    document.NewLineIndex(data),
			Encoding: v.Encoding,
			Root:     tree.RootNode(),
		})
		tree.Close()
	}

	return out
}

func variableScope(n *tree_sitter.Node, name string, src []byte) *tree_sitter.Node {
	fn := findEnclosingCallable(n)
	for fn != nil && capturesVariable(fn, name, src) {
		fn = findEnclosingCallable(fn.Parent())
	}
	return fn
}

// During conflict checks, follow captures of the original name while
// looking for variables that would shadow the replacement.
func walkVarRefs(ctx context.Context, n *tree_sitter.Node, varName, capture string, v document.View, out *[]lsp.Location) {
	if ctx.Err() != nil {
		return
	}
	if n.Kind() == "variable_name" {
		if parent := n.Parent(); parent != nil && (parent.Kind() == "property_element" || parent.Kind() == "scoped_property_access_expression" && fieldEqual(parent, "name", n)) {
			return
		}
		if n.Utf8Text(v.Src) == varName {
			*out = append(*out, lsp.Location{
				URI:   v.URI,
				Range: v.Lines.RangeFromNode(n, v.Encoding),
			})
		}
		return
	}
	for i := uint(0); i < n.NamedChildCount(); i++ {
		if c := n.NamedChild(i); c != nil && (!isCallable(c) || capturesVariable(c, capture, v.Src)) {
			walkVarRefs(ctx, c, varName, capture, v, out)
		}
	}
}

// Arrow functions capture outer variables implicitly. Ordinary closures
// require an explicit use list. A parameter shadows the outer variable.
func capturesVariable(fn *tree_sitter.Node, name string, src []byte) bool {
	if fn.Kind() == "arrow_function" {
		if params := fn.ChildByFieldName("parameters"); params != nil {
			for i := uint(0); i < params.NamedChildCount(); i++ {
				if pn := params.NamedChild(i).ChildByFieldName("name"); pn != nil && pn.Utf8Text(src) == name {
					return false
				}
			}
		}
		return true
	}
	if fn.Kind() != "anonymous_function" && fn.Kind() != "anonymous_function_creation_expression" {
		return false
	}
	for i := uint(0); i < fn.NamedChildCount(); i++ {
		c := fn.NamedChild(i)
		if c.Kind() != "anonymous_function_use_clause" {
			continue
		}
		for j := uint(0); j < c.NamedChildCount(); j++ {
			if strings.TrimLeft(c.NamedChild(j).Utf8Text(src), "& \t") == name {
				return true
			}
		}
	}
	return false
}
