package analysis

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"

	tree_sitter "github.com/tree-sitter/go-tree-sitter"
	"github.com/weeisc/phplsp/internal/config"
	"github.com/weeisc/phplsp/internal/document"
	"github.com/weeisc/phplsp/internal/index"
	"github.com/weeisc/phplsp/internal/lsp"
)

// Expand directory moves against the pre-rename index, not the filesystem.
// Clients can send didRenameFiles after the old directory has disappeared.
func MovedFiles(idx *index.Index, files []lsp.FileRename) []lsp.FileRename {
	var out []lsp.FileRename
	var uris []string
	for _, f := range files {
		from, to := document.NormalizeURI(f.OldURI), document.NormalizeURI(f.NewURI)
		if strings.HasSuffix(strings.ToLower(from), ".php") {
			out = append(out, lsp.FileRename{OldURI: from, NewURI: to})
			continue
		}
		if uris == nil {
			uris = idx.IndexedURIs()
		}
		prefix := strings.TrimSuffix(from, "/") + "/"
		for _, uri := range uris {
			if suffix, ok := strings.CutPrefix(uri, prefix); ok {
				out = append(out, lsp.FileRename{OldURI: uri, NewURI: strings.TrimSuffix(to, "/") + "/" + suffix})
			}
		}
	}
	return out
}

func psrClass(cfg config.Config, uri string) string {
	path, ok := config.URIToPath(uri)
	if !ok || filepath.Ext(path) != ".php" {
		return ""
	}
	best := 0
	name := ""
	for prefix, dirs := range cfg.PSR4 {
		for _, dir := range dirs {
			if len(dir) < best {
				continue
			}
			rel, err := filepath.Rel(dir, path)
			if err != nil || !filepath.IsLocal(rel) {
				continue
			}
			candidate := prefix + strings.ReplaceAll(strings.TrimSuffix(filepath.ToSlash(rel), ".php"), "/", `\`)
			if len(dir) == best && name != candidate {
				candidate = ""
			}
			name, best = candidate, len(dir)
		}
	}
	return name
}

type classMove struct {
	from, to, namespace, name string
}

func FileRenameEdits(ctx context.Context, idx *index.Index, cfg config.Config, files []lsp.FileRename, enc document.Encoding, open map[string][]byte) *lsp.WorkspaceEdit {
	moves := map[string]classMove{}
	current := map[string]classMove{}
	targets := map[string]bool{}
	candidates := map[string]bool{}
	for _, f := range MovedFiles(idx, files) {
		if ctx.Err() != nil {
			return nil
		}
		if !idx.DiagnosticFile(f.OldURI) || !idx.DiagnosticFile(f.NewURI) {
			continue
		}
		from, to := psrClass(cfg, f.OldURI), psrClass(cfg, f.NewURI)
		if from == "" || from == to || !strings.Contains(from, `\`) || !strings.Contains(to, `\`) {
			continue
		}
		t := idx.FindType(from)
		if t == nil || document.NormalizeURI(t.URI) != f.OldURI {
			continue
		}
		target := strings.ToLower(to)
		if other := idx.FindType(to); other != nil && other != t || targets[target] {
			return nil
		}
		targets[target] = true
		cut := strings.LastIndexByte(to, '\\')
		m := classMove{from, to, to[:cut], to[cut+1:]}
		if !validName(&t.Symbol, m.name) {
			return nil
		}
		for _, part := range strings.Split(m.namespace, `\`) {
			if !identifier.MatchString(part) {
				return nil
			}
		}
		moves[strings.ToLower(from)] = m
		current[f.OldURI] = m
		candidates[f.OldURI] = true
		for _, uri := range idx.ReferenceCandidates(t.Name) {
			candidates[uri] = true
		}
	}
	if len(moves) == 0 {
		return nil
	}
	// A single base class can have hundreds of callers. Each worker owns
	// its parser. Discard the complete edit if any candidate cannot be read.
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	jobs := make(chan string, len(candidates))
	for uri := range candidates {
		if idx.DiagnosticFile(uri) {
			jobs <- uri
		}
	}
	close(jobs)
	changes := map[string][]lsp.TextEdit{}
	var mu sync.Mutex
	var workers sync.WaitGroup
	for range min(4, runtime.GOMAXPROCS(0), len(jobs)) {
		workers.Add(1)
		go func() {
			defer workers.Done()
			docs, err := document.NewManager(enc)
			if err != nil {
				cancel()
				return
			}
			defer docs.CloseAll()
			for uri := range jobs {
				if ctx.Err() != nil {
					return
				}
				src, ok := open[uri]
				if !ok {
					path, _ := config.URIToPath(uri)
					src, err = os.ReadFile(path)
					if err != nil {
						cancel()
						return
					}
				}
				docs.Open(uri, 0, string(src))
				var edits []lsp.TextEdit
				valid := false
				docs.WithDocument(uri, func(v document.View) { edits, valid = moveReferences(ctx, v, idx, moves, current[uri]) })
				docs.Close(uri)
				if !valid {
					cancel()
					return
				}
				if len(edits) > 0 {
					mu.Lock()
					changes[uri] = edits
					mu.Unlock()
				}
			}
		}()
	}
	workers.Wait()
	if ctx.Err() != nil || len(changes) == 0 {
		return nil
	}
	return &lsp.WorkspaceEdit{Changes: changes}
}

func moveReferences(ctx context.Context, v document.View, idx *index.Index, moves map[string]classMove, own classMove) ([]lsp.TextEdit, bool) {
	var edits []lsp.TextEdit
	replace := func(a, b uint, text string) {
		if string(v.Src[a:b]) != text {
			edits = append(edits, lsp.TextEdit{Range: v.Lines.RangeFromBytes(a, b, v.Encoding), NewText: text})
		}
	}
	sc := index.ParseFileScope(v.Root, v.Src, 0)
	moving := own.to != ""
	if moving && (v.Root.HasError() || sc.ClassImports[strings.ToLower(own.name)] != "") {
		return nil, false
	}
	namespaces, types := 0, 0
	for i := uint(0); i < v.Root.NamedChildCount(); i++ {
		if v.Root.NamedChild(i).Kind() == "namespace_definition" {
			namespaces++
		}
	}
	if moving && namespaces != 1 {
		return nil, false
	}
	// An explicit alias keeps its spelling, including when the class changes
	// name. If the new local name would collide, retain the old name as an alias.
	locals := map[string]string{}
	claimed := map[string]bool{}
	valid := true
	importDecl := func(n *tree_sitter.Node) {
		prefix := ""
		if n.ChildByFieldName("body") != nil {
			if p := findFirstNamedChild(n, "namespace_name"); p != nil {
				prefix = strings.Trim(p.Utf8Text(v.Src), `\`) + `\`
			}
		}
		var lines []string
		changed := false
		for _, c := range readImports(n, v.Src).clauses {
			raw := c.node.NamedChild(0)
			fqn := prefix + strings.TrimLeft(raw.Utf8Text(v.Src), `\`)
			alias := ""
			if c.node.ChildByFieldName("alias") != nil {
				alias = " as " + c.alias
			}
			if m, ok := moves[strings.ToLower(fqn)]; ok && c.kind == "class" {
				local := c.alias
				if alias == "" {
					local = m.name
					key := strings.ToLower(local)
					if !strings.EqualFold(local, c.alias) && (claimed[key] || sc.ClassImports[key] != "" || idx.FindType(sc.Namespace+`\`+local) != nil) {
						local = c.alias
						alias = " as " + local
					}
				}
				claimed[strings.ToLower(local)] = true
				locals[strings.ToLower(c.alias)] = local
				changed = true
				fqn = m.to
				if prefix == "" {
					text := fqn
					if c.node.ChildByFieldName("alias") == nil {
						text += alias
					}
					replace(raw.StartByte(), raw.EndByte(), text)
				}
			}
			keyword := ""
			if c.kind != "class" {
				keyword = c.kind + " "
			}
			lines = append(lines, "use "+keyword+fqn+alias+";")
		}
		if changed && prefix != "" {
			if findFirstNamedChild(n.ChildByFieldName("body"), "comment") != nil {
				valid = false
				return
			}
			newline := "\n"
			if strings.Contains(string(v.Src), "\r\n") {
				newline = "\r\n"
			}
			replace(n.StartByte(), n.EndByte(), strings.Join(lines, newline))
		}
	}
	reference := func(a, b uint) {
		raw := string(v.Src[a:b])
		lower := strings.ToLower(raw)
		if lower == "self" || lower == "static" || lower == "parent" {
			return
		}
		old := sc.ResolveClass(raw)
		if strings.HasPrefix(lower, `namespace\`) {
			old = sc.Namespace + raw[len("namespace"):]
		}
		m, changed := moves[strings.ToLower(old)]
		first, _, _ := strings.Cut(lower, `\`)
		if !changed {
			// The moved class still refers to its former neighbours. Preserve their
			// identity rather than silently binding to names in the new namespace.
			if moving && own.namespace != sc.Namespace && first != "" && sc.ClassImports[first] == "" && idx.FindType(old) != nil {
				replace(a, b, `\`+old)
			}
			return
		}
		if local := locals[lower]; local != "" {
			replace(a, b, local)
			return
		}
		ns := sc.Namespace
		if moving {
			ns = own.namespace
		}
		if first != "" && ns == m.namespace && sc.ClassImports[strings.ToLower(m.name)] == "" {
			replace(a, b, m.name)
		} else {
			replace(a, b, `\`+m.to)
		}
	}
	var walk func(*tree_sitter.Node)
	walk = func(n *tree_sitter.Node) {
		if !valid || ctx.Err() != nil {
			return
		}
		switch n.Kind() {
		case "namespace_definition":
			if namespaces > 1 {
				sc = index.ParseFileScope(v.Root, v.Src, n.EndByte())
				locals = map[string]string{}
				claimed = map[string]bool{}
			}
			if moving {
				ns := n.ChildByFieldName("name")
				if ns == nil {
					valid = false
					return
				}
				replace(ns.StartByte(), ns.EndByte(), own.namespace)
			}
		case "namespace_use_declaration":
			importDecl(n)
			return
		case "class_declaration", "interface_declaration", "enum_declaration", "trait_declaration":
			if moving {
				types++
				name := n.ChildByFieldName("name")
				if name == nil || !strings.EqualFold(sc.Namespace+`\`+name.Utf8Text(v.Src), own.from) {
					valid = false
					return
				}
				replace(name.StartByte(), name.EndByte(), own.name)
			}
		case "name", "qualified_name", "relative_name":
			if nameUseKind(n) == "class" {
				reference(n.StartByte(), n.EndByte())
			}
			return
		case "comment":
			if strings.HasPrefix(n.Utf8Text(v.Src), "/**") {
				for _, span := range docName.FindAllIndex(v.Src[n.StartByte():n.EndByte()], -1) {
					a, b := n.StartByte()+uint(span[0]), n.StartByte()+uint(span[1])
					if _, match := moves[strings.ToLower(sc.ResolveClass(string(v.Src[a:b])))]; !match && !moving {
						continue
					}
					if sym := docTarget(n, v.Src, int(a), sc, own.from, idx); isTypeSymbol(sym) {
						reference(a, b)
					}
				}
			}
			return
		}
		for i := uint(0); i < n.NamedChildCount(); i++ {
			walk(n.NamedChild(i))
		}
	}
	walk(v.Root)
	return edits, valid && (!moving || types == 1)
}
