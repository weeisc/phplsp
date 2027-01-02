package index

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	tree_sitter "github.com/tree-sitter/go-tree-sitter"
	"github.com/weeisc/phplsp/internal/config"
	"github.com/weeisc/phplsp/internal/document"
	"github.com/weeisc/phplsp/internal/lsp"
)

// LaravelKey stores literal names and positions only, never configuration values.
type LaravelKey struct {
	Kind, Name  string
	Range       lsp.Range
	Declaration bool
}

func (idx *Index) LaravelKeyAt(uri string, p lsp.Position) (LaravelKey, bool) {
	uri = document.NormalizeURI(uri)
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	for _, k := range idx.keyFiles[uri] {
		if k.Range.Start.Line == p.Line && k.Range.Start.Character <= p.Character && p.Character <= k.Range.End.Character {
			return k, true
		}
	}
	return LaravelKey{}, false
}

func (idx *Index) LaravelLocations(key LaravelKey, definitions, uses bool) []lsp.Location {
	if key.Name == "" {
		return nil
	}
	var out []lsp.Location
	idx.mu.RLock()
	for uri, keys := range idx.keyFiles {
		for _, k := range keys {
			if k.Kind == key.Kind && k.Name == key.Name && (k.Declaration && definitions || !k.Declaration && uses) {
				out = append(out, lsp.Location{URI: uri, Range: k.Range})
			}
		}
	}
	idx.mu.RUnlock()
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.URI != b.URI {
			return a.URI < b.URI
		}
		if a.Range.Start.Line != b.Range.Start.Line {
			return a.Range.Start.Line < b.Range.Start.Line
		}
		return a.Range.Start.Character < b.Range.Start.Character
	})
	// Prefer the active environment. Other profiles are fallbacks only.
	if key.Kind == "env" && definitions {
		active := false
		for _, loc := range out {
			if strings.HasSuffix(loc.URI, "/.env") {
				active = true
				break
			}
		}
		if active {
			kept := out[:0]
			for _, loc := range out {
				if !strings.HasPrefix(filepath.Base(loc.URI), ".env.") {
					kept = append(kept, loc)
				}
			}
			out = kept
		}
	}
	return out
}

func (idx *Index) LaravelNames(kind, prefix string) []string {
	prefix = strings.ToLower(prefix)
	names := map[string]bool{}
	idx.mu.RLock()
	for _, keys := range idx.keyFiles {
		for _, k := range keys {
			if k.Declaration && k.Kind == kind && strings.HasPrefix(strings.ToLower(k.Name), prefix) {
				names[k.Name] = true
			}
		}
	}
	idx.mu.RUnlock()
	out := make([]string, 0, len(names))
	for name := range names {
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

func (idx *Index) resourcePath(path string) string {
	rel, err := filepath.Rel(idx.cfg.RootPath, path)
	if err != nil || !filepath.IsLocal(rel) {
		return ""
	}
	return filepath.ToSlash(rel)
}

var envAssignment = regexp.MustCompile(`^[ \t]*(?:export[ \t]+)?([a-zA-Z_][a-zA-Z_0-9]*)[ \t]*=`)

// Non-PHP resources never enter the PHP parser, diagnostics or disk cache.
func (idx *Index) refreshResource(path string, deleted bool) {
	rel := idx.resourcePath(path)
	env := rel == ".env" || strings.HasPrefix(rel, ".env.") && !strings.Contains(rel, "/")
	dir := filepath.ToSlash(filepath.Dir(rel))
	if !env && !(strings.HasSuffix(rel, ".json") && (dir == "lang" || dir == "resources/lang")) {
		return
	}
	if idx.excludedPath(path) {
		return
	}
	uri := config.PathToURI(path)
	idx.mu.Lock()
	idx.revisions[uri]++
	rev := idx.revisions[uri]
	idx.mu.Unlock()
	var keys []LaravelKey
	if !deleted {
		if info, err := os.Lstat(path); err == nil && info.Mode().IsRegular() && info.Size() <= 2*1024*1024 {
			if data, err := os.ReadFile(path); err == nil {
				keys = resourceKeys(data, env, idx.positionEncoding())
			}
		}
	}
	idx.mu.Lock()
	defer idx.mu.Unlock()
	if rev == idx.revisions[uri] {
		if len(keys) == 0 {
			delete(idx.keyFiles, uri)
		} else {
			idx.keyFiles[uri] = keys
		}
	}
}

func resourceKeys(src []byte, env bool, enc document.Encoding) []LaravelKey {
	lines := document.NewLineIndex(src)
	var keys []LaravelKey
	if env {
		// A quoted value may span lines that look like assignments.
		var quote byte
		for start := 0; start < len(src); {
			line, _, _ := bytes.Cut(src[start:], []byte("\n"))
			base := start
			start += len(line) + 1
			if quote == 0 {
				m := envAssignment.FindSubmatchIndex(line)
				if m == nil {
					continue
				}
				keys = append(keys, LaravelKey{"env", string(line[m[2]:m[3]]), lines.RangeFromBytes(uint(base+m[2]), uint(base+m[3]), enc), true})
				line = bytes.TrimLeft(line[m[1]:], " \t")
				if len(line) == 0 || line[0] != '"' && line[0] != '\'' {
					continue
				}
				quote = line[0]
				line = line[1:]
			}
			for i := 0; i < len(line); i++ {
				if line[i] == '\\' {
					i++
					continue
				}
				if line[i] == quote {
					quote = 0
					break
				}
			}
		}
		return keys
	}
	dec := json.NewDecoder(bytes.NewReader(src))
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		return nil
	}
	for dec.More() {
		start := int(dec.InputOffset())
		tok, err := dec.Token()
		name, ok := tok.(string)
		if !ok || err != nil {
			return nil
		}
		end := int(dec.InputOffset())
		start += bytes.IndexByte(src[start:end], '"') + 1
		var value json.RawMessage
		if dec.Decode(&value) != nil {
			return nil
		}
		if name != "" && !strings.ContainsAny(name, "\r\n") {
			keys = append(keys, LaravelKey{"trans", name, lines.RangeFromBytes(uint(start), uint(end-1), enc), true})
		}
	}
	return keys
}

func (idx *Index) phpKeys(uri string, src []byte, lines *document.LineIndex, root *tree_sitter.Node, enc document.Encoding, sc *FileScope) []LaravelKey {
	path, ok := config.URIToPath(uri)
	if !ok {
		return nil
	}
	rel := idx.resourcePath(path)
	if rel == "" || strings.HasPrefix(rel, "vendor/") {
		return nil
	}
	var keys []LaravelKey
	if view, ok := strings.CutPrefix(rel, "resources/views/"); ok {
		for _, ext := range []string{".blade.php", ".php"} {
			if name, ok := strings.CutSuffix(view, ext); ok {
				keys = append(keys, LaravelKey{"view", strings.ReplaceAll(name, "/", "."), lsp.Range{}, true})
				break
			}
		}
	}
	add := func(kind, name string, n *tree_sitter.Node, decl bool) {
		if n == nil || kind == "" || decl && name == "" {
			return
		}
		start, end := n.StartByte(), n.EndByte()
		if n.Kind() == "string" || n.Kind() == "encapsed_string" {
			if end-start < 2 {
				return
			}
			start++
			end--
		}
		rng := lines.RangeFromBytes(start, end, enc)
		if rng.Start.Line == rng.End.Line {
			keys = append(keys, LaravelKey{kind, name, rng, decl})
		}
	}
	stem := strings.TrimSuffix(rel, ".php")
	kind, prefix := "", ""
	if cfg, ok := strings.CutPrefix(stem, "config/"); ok {
		kind, prefix = "config", strings.ReplaceAll(cfg, "/", ".")
	} else if lang, ok := strings.CutPrefix(strings.TrimPrefix(stem, "resources/"), "lang/"); ok {
		if _, group, ok := strings.Cut(lang, "/"); ok {
			kind, prefix = "trans", strings.ReplaceAll(group, "/", ".")
		}
	}
	if kind != "" {
		var array func(*tree_sitter.Node, string)
		array = func(n *tree_sitter.Node, base string) {
			if n == nil || n.Kind() != "array_creation_expression" {
				return
			}
			for i := uint(0); i < n.NamedChildCount(); i++ {
				pair := n.NamedChild(i)
				if pair.Kind() != "array_element_initializer" || pair.NamedChildCount() < 2 {
					continue
				}
				key := pair.NamedChild(0)
				name := literal(key, src)
				if key.Kind() == "integer" {
					name = key.Utf8Text(src)
				}
				if name == "" {
					continue
				}
				full := base + "." + name
				add(kind, full, key, true)
				array(pair.NamedChild(pair.NamedChildCount()-1), full)
			}
		}
		for i := uint(0); i < root.NamedChildCount(); i++ {
			n := root.NamedChild(i)
			if n.Kind() == "return_statement" && n.NamedChildCount() > 0 {
				add(kind, prefix, n.Child(0), true)
				array(n.NamedChild(n.NamedChildCount()-1), prefix)
			}
		}
	}
	collectKeyCalls(root, src, sc, add)
	return keys
}

func IsRouterCall(call *tree_sitter.Node, src []byte, sc *FileScope) bool {
	for call != nil && call.ChildByFieldName("name") != nil {
		switch call.Kind() {
		case "scoped_call_expression":
			scope := call.ChildByFieldName("scope")
			if scope == nil {
				return false
			}
			raw := scope.Utf8Text(src)
			class := sc.ResolveClass(raw)
			return strings.EqualFold(class, "Illuminate\\Support\\Facades\\Route") || strings.EqualFold(class, "Route") || raw == "Route" && sc.ClassImports["route"] == ""
		case "member_call_expression":
			call = call.ChildByFieldName("object")
			if call != nil && call.Kind() == "variable_name" {
				return call.Utf8Text(src) == "$router" || call.Utf8Text(src) == "$route"
			}
		default:
			return false
		}
	}
	return false
}
