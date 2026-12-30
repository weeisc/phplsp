package index

import (
	"github.com/weeisc/phplsp/internal/config"
	"github.com/weeisc/phplsp/internal/document"
	"path/filepath"
	"strings"
)

// Dependencies can be indexed for resolution without publishing diagnostics
// for their implementation or for generated templates.
func (idx *Index) DiagnosticFile(uri string) bool {
	path, ok := config.URIToPath(uri)
	if !ok || idx.cfg.RootPath == "" || !strings.EqualFold(filepath.Ext(path), ".php") || strings.HasSuffix(strings.ToLower(path), ".blade.php") || idx.excludedPath(path) {
		return false
	}
	rel, err := filepath.Rel(idx.cfg.RootPath, path)
	if err != nil || !filepath.IsLocal(rel) {
		return false
	}
	for _, dir := range strings.Split(filepath.ToSlash(filepath.Dir(rel)), "/") {
		if dir == "vendor" || idx.skipDirectory(dir) {
			return false
		}
	}
	return true
}

// Take both sides of a replacement: renames and removals invalidate callers
// of the old name too. Do not retain the file or AST in the diagnostic queue.
func (idx *Index) Declarations(uri string) ([32]byte, []string) {
	key := document.NormalizeURI(uri)
	idx.mu.RLock()
	f := idx.files[key]
	idx.mu.RUnlock()
	if f == nil {
		return [32]byte{}, nil
	}
	var names []string
	for _, t := range f.Types {
		names = append(names, t.Name)
		for member := range t.ContextWrites {
			names = append(names, member)
		}
	}
	for _, fn := range f.Functions {
		names = append(names, fn.Name)
	}
	for _, c := range f.Consts {
		names = append(names, c.Name)
	}
	return f.digest, names
}

// Resolve the receiver after indexing so inherited fields work regardless of
// file order. Never add a dynamic write to the declared or static members.
func (idx *Index) HasContextWrite(class, member string) bool {
	type target struct{ owner, field string }
	var targets []target
	idx.mu.RLock()
	for uri := range idx.byName[nameKey(member)] {
		for _, t := range idx.files[uri].Types {
			for _, field := range t.ContextWrites[member] {
				targets = append(targets, target{t.FQN, field})
			}
		}
	}
	idx.mu.RUnlock()
	for _, t := range targets {
		p := idx.FindProperty(t.owner, t.field)
		if p != nil && !p.IsStatic && strings.EqualFold(p.ObjectType, class) {
			return true
		}
	}
	return false
}

// Reuse the reference index. Follow inheritance through intermediate classes
// so changing a base method also refreshes callers of its descendants.
func (idx *Index) Dependents(names map[string]bool) map[string]bool {
	result := map[string]bool{}
	var pending []string
	for n := range names {
		pending = append(pending, n)
	}
	for len(pending) > 0 {
		n := pending[0]
		pending = pending[1:]
		for _, uri := range idx.ReferenceCandidates(n) {
			if !result[uri] && !idx.DiagnosticFile(uri) {
				continue
			}
			result[uri] = true
			idx.mu.RLock()
			if f := idx.files[uri]; f != nil {
				for _, t := range f.Types {
					if names[t.Name] {
						continue
					}
					inherits := strings.EqualFold(shortName(t.Parent), n)
					for _, list := range [][]string{t.Interfaces, t.Traits} {
						for _, base := range list {
							if strings.EqualFold(shortName(base), n) {
								inherits = true
							}
						}
					}
					if inherits {
						names[t.Name] = true
						pending = append(pending, t.Name)
						// An inherited receiver may now point to a different class.
						for member := range t.ContextWrites {
							if !names[member] {
								names[member] = true
								pending = append(pending, member)
							}
						}
					}
				}
			}
			idx.mu.RUnlock()
		}
	}
	return result
}
