package analysis

import (
	"bytes"
	"context"
	"slices"
	"sort"
	"strings"

	"github.com/weeisc/phplsp/internal/config"
	"github.com/weeisc/phplsp/internal/document"
	"github.com/weeisc/phplsp/internal/index"
	"github.com/weeisc/phplsp/internal/lsp"
)

// Keep import cleanup and save actions independent of workspace indexing.
func LocalCodeActions(v document.View, p lsp.CodeActionParams) bool {
	for _, kind := range p.Context.Only {
		if kind == "refactor" || strings.HasPrefix(kind, "refactor.") {
			return false
		}
	}
	if len(p.Context.Only) == 0 && refactorContext(v, p) {
		return false
	}
	if len(p.Context.Only) > 0 && !slices.Contains(p.Context.Only, "quickfix") {
		return true
	}
	if d := declarationAt(v, uint(v.Lines.OffsetFromPosition(p.Range.Start, v.Encoding))); d != nil && d.Kind() == "class_declaration" {
		return false
	}
	for _, d := range p.Context.Diagnostics {
		if d.Code == "php-unused-import" || d.Code == "php-unused-variable" || d.Code == "php-deprecated" {
			return true
		}
	}
	n := nodeAtOffset(v.Root, uint(v.Lines.OffsetFromPosition(p.Range.Start, v.Encoding)))
	return n == nil || (n.Kind() != "name" || nameUseKind(n) != "class") && findAncestorKind(n, "method_declaration") == nil
}

func CodeActions(ctx context.Context, v document.View, idx *index.Index, p lsp.CodeActionParams, version config.PHPVersion) []lsp.CodeAction {
	out := make([]lsp.CodeAction, 0)
	wants := func(kind string) bool {
		for _, only := range p.Context.Only {
			if kind == only || strings.HasPrefix(kind, only+".") {
				return true
			}
		}
		return len(p.Context.Only) == 0
	}
	start, end := v.Lines.OffsetFromPosition(p.Range.Start, v.Encoding), v.Lines.OffsetFromPosition(p.Range.End, v.Encoding)
	intersects := func(r lsp.Range) bool {
		return start <= v.Lines.OffsetFromPosition(r.End, v.Encoding) && end >= v.Lines.OffsetFromPosition(r.Start, v.Encoding)
	}
	add := func(title, kind string, edits []lsp.TextEdit, diags ...lsp.Diagnostic) {
		out = append(out, lsp.CodeAction{Title: title, Kind: kind, Diagnostics: diags, Edit: &lsp.WorkspaceEdit{Changes: map[string][]lsp.TextEdit{v.URI: edits}}})
	}
	var all []lsp.TextEdit
	for _, g := range unusedImports(v) {
		all = append(all, g.edits(v, nil)...)
		if wants("quickfix") {
			for _, c := range g.clauses {
				if !c.unused {
					continue
				}
				d := c.diagnostic(v)
				if intersects(d.Range) || (start == end && p.Range.Start.Line == d.Range.Start.Line) {
					add("Remove unused import "+c.alias, "quickfix", g.edits(v, c.node), d)
				}
			}
		}
	}
	if len(all) > 0 && wants("source.organizeImports") {
		add("Remove unused imports", "source.organizeImports", all)
	}
	fixAll := len(p.Context.Only) > 0 && wants("source.fixAll.phplsp")
	if v.Root != nil && !v.Root.HasError() && (fixAll || wants("quickfix")) {
		if !version.LessThan(config.PHP82) && (bytes.Contains(v.Src, []byte("${")) || !version.LessThan(config.PHP84)) {
			for _, d := range VersionDiagnostics(v, version) {
				if d.Code != "php-deprecated" || !fixAll && !intersects(d.Range) {
					continue
				}
				if title, edit := versionFix(v, d, version); title != "" {
					all = append(all, edit)
					if wants("quickfix") && intersects(d.Range) {
						add(title, "quickfix", []lsp.TextEdit{edit}, d)
					}
				}
			}
		}
		if fixAll && len(all) > 0 {
			add("Apply safe PHP fixes", "source.fixAll.phplsp", all)
		}
		if wants("quickfix") {
			if edit, d, ok := unusedAssignment(v, nodeAtOffset(v.Root, uint(start))); ok {
				add("Remove unused assignment and keep call", "quickfix", []lsp.TextEdit{edit}, d)
			}
		}
	}
	if idx != nil && v.Root != nil && !v.Root.HasError() && ctx.Err() == nil {
		out = append(out, refactorActions(v, idx, p, version, wants)...)
	}
	if idx == nil || !wants("quickfix") || ctx.Err() != nil {
		return out
	}
	n := nodeAtOffset(v.Root, uint(start))
	if n == nil {
		return out
	}
	if n.Kind() == "name" && nameUseKind(n) == "class" {
		name := n.Utf8Text(v.Src)
		sc := index.ParseFileScope(v.Root, v.Src, uint(start))
		if sc.ClassImports[strings.ToLower(name)] == "" && idx.FindType(sc.ResolveClass(name)) == nil {
			var matches []string
			for _, ts := range idx.AllTypes() {
				if ctx.Err() != nil {
					return nil
				}
				if strings.EqualFold(ts.Name, name) && !strings.EqualFold(sc.Namespace, ts.Container) {
					matches = append(matches, ts.FQN)
				}
			}
			sort.Strings(matches)
			if insertUse := useInsertion(v, uint(start)); insertUse != nil {
				for _, fqn := range matches {
					add("Import "+fqn, "quickfix", []lsp.TextEdit{insertUse(fqn)})
				}
			}
		}
	}
	// Only remove a standalone Override attribute after confirming the
	// diagnostic on the current snapshot. Other attributes must survive.
	if method := findAncestorKind(n, "method_declaration"); method != nil {
		if attrs := method.ChildByFieldName("attributes"); attrs != nil {
			for _, d := range SemanticDiagnostics(v, idx, version) {
				if d.Code != "php-override-missing" || !intersects(d.Range) || d.Range != v.Lines.RangeFromNode(method.ChildByFieldName("name"), v.Encoding) {
					continue
				}
				for i := uint(0); i < attrs.NamedChildCount(); i++ {
					group := attrs.NamedChild(i)
					raw := strings.ToLower(group.Utf8Text(v.Src))
					if raw == "#[override]" || raw == "#[\\override]" {
						add("Remove invalid #[Override]", "quickfix", []lsp.TextEdit{{Range: v.Lines.RangeFromNode(group, v.Encoding)}}, d)
						break
					}
				}
			}
		}
	}
	return out
}
