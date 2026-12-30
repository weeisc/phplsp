package index

import (
	"path"
	"runtime"
	"strings"
)

// Match root-relative paths. A matched directory excludes all descendants,
// including files loaded later through Composer or a file watcher.
func (idx *Index) matchesExclude(rel string) bool {
	if runtime.GOOS == "windows" {
		rel = strings.ToLower(rel)
	}
	parts := strings.Split(rel, "/")
	for _, raw := range idx.cfg.IndexExclude {
		pattern := strings.Trim(strings.ReplaceAll(strings.TrimSpace(raw), "\\", "/"), "/")
		pattern = strings.TrimPrefix(pattern, "./")
		if pattern == "" {
			continue
		}
		if runtime.GOOS == "windows" {
			pattern = strings.ToLower(pattern)
		}
		if !strings.Contains(pattern, "/") {
			pattern = "**/" + pattern
		}
		if matchPath(strings.Split(pattern, "/"), parts) {
			return true
		}
	}
	return false
}

// A whole ** component consumes zero or more directories. Only the most
// recent wildcard needs a retry, avoiding recursive glob expansion.
func matchPath(pattern, parts []string) bool {
	star, retry := -1, 0
	i, j := 0, 0
	for i < len(pattern) {
		if pattern[i] == "**" {
			star, retry = i, j
			i++
			continue
		}
		if j == len(parts) {
			return false
		}
		if ok, _ := path.Match(pattern[i], parts[j]); ok {
			i++
			j++
		} else if star >= 0 {
			retry++
			i, j = star+1, retry
		} else {
			return false
		}
	}
	return true
}
