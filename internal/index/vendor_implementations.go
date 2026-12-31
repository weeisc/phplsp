package index

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/weeisc/phplsp/internal/config"
)

// LoadImplementationCandidates augments the reverse inheritance graph only
// when navigating inside a lazily loaded Composer package. Word hits include
// import aliases. Only parsed inheritance edges qualify as implementations.
func (idx *Index) LoadImplementationCandidates(ctx context.Context, root string) {
	if ctx.Err() != nil || idx.cfg.IndexVendor || idx.cfg.RootPath == "" {
		return
	}
	t := idx.FindType(root)
	if t == nil {
		return
	}
	path, ok := config.URIToPath(t.URI)
	if !ok {
		return
	}
	vendor := filepath.Join(idx.cfg.RootPath, "vendor")
	rel, err := filepath.Rel(vendor, path)
	if err != nil || !filepath.IsLocal(rel) {
		return
	}
	parts := strings.Split(filepath.ToSlash(rel), "/")
	if len(parts) < 3 {
		return
	}
	pkg := filepath.Join(vendor, parts[0], parts[1])
	extends, implements, use := nameKey("extends"), nameKey("implements"), nameKey("use")
	candidates := map[uint32][]string{}
	_ = filepath.WalkDir(pkg, func(full string, d fs.DirEntry, err error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if idx.skipDirectory(d.Name()) || idx.excludedPath(full) {
				return filepath.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() || !strings.EqualFold(filepath.Ext(full), ".php") || idx.excludedPath(full) {
			return nil
		}
		uri := config.PathToURI(full)
		idx.mu.RLock()
		file := idx.files[uri]
		idx.mu.RUnlock()
		var names []uint32
		if file != nil {
			names = file.Names
		} else if src, err := os.ReadFile(full); err == nil {
			names = identifierNames(src)
		}
		if slices.Contains(names, extends) || slices.Contains(names, implements) || t.IsTrait && slices.Contains(names, use) {
			for _, key := range names {
				candidates[key] = append(candidates[key], full)
			}
		}
		return nil
	})
	queue := []*TypeSymbol{t}
	seen := map[string]bool{}
	for len(queue) > 0 && ctx.Err() == nil {
		parent := queue[0]
		queue = queue[1:]
		id := strings.ToLower(parent.FQN)
		if seen[id] {
			continue
		}
		seen[id] = true
		for _, full := range candidates[nameKey(parent.Name)] {
			if ctx.Err() != nil {
				return
			}
			idx.loadFileByPath(full)
			uri := config.PathToURI(full)
			idx.mu.RLock()
			file := idx.files[uri]
			idx.mu.RUnlock()
			if file == nil {
				continue
			}
			matches := func(base string) bool { return strings.EqualFold(base, parent.FQN) }
			for _, child := range file.Types {
				if matches(child.Parent) || slices.ContainsFunc(child.Interfaces, matches) || slices.ContainsFunc(child.Traits, matches) {
					queue = append(queue, child)
				}
			}
		}
	}
}
