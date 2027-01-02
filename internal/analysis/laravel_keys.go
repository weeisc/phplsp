package analysis

import (
	"fmt"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/weeisc/phplsp/internal/config"
	"github.com/weeisc/phplsp/internal/document"
	"github.com/weeisc/phplsp/internal/index"
	"github.com/weeisc/phplsp/internal/lsp"
)

var keyLabels = map[string]string{"config": "配置", "env": "环境变量", "view": "视图", "trans": "翻译", "route": "命名路由"}

func laravelHover(idx *index.Index, key index.LaravelKey) *lsp.Hover {
	locs := idx.LaravelLocations(key, true, false)
	if len(locs) == 0 {
		return nil
	}
	clean := func(value string) string { return strings.ReplaceAll(value, "`", "ˋ") }
	var b strings.Builder
	fmt.Fprintf(&b, "**Laravel · %s**  \n`%s`", keyLabels[key.Kind], clean(key.Name))
	for i, loc := range locs {
		if i == 6 {
			fmt.Fprintf(&b, "\n\n另有 %d 个定义", len(locs)-i)
			break
		}
		path, ok := config.URIToPath(loc.URI)
		if !ok {
			continue
		}
		rel, err := filepath.Rel(idx.RootPath(), path)
		if err == nil {
			fmt.Fprintf(&b, "\n\n`%s:%d`", clean(filepath.ToSlash(rel)), loc.Range.Start.Line+1)
		}
	}
	return &lsp.Hover{Contents: lsp.MarkupContent{Kind: lsp.MarkupMarkdown, Value: b.String()}, Range: &key.Range}
}

func laravelCompletion(v document.View, idx *index.Index, key index.LaravelKey, off int) lsp.CompletionList {
	start := v.Lines.OffsetFromPosition(key.Range.Start, v.Encoding)
	list := lsp.CompletionList{Items: []lsp.CompletionItem{}}
	if start < 1 || start > off || off > len(v.Src) {
		return list
	}
	prefix := string(v.Src[start:off])
	if key.Kind == "view" {
		prefix = strings.ReplaceAll(prefix, "/", ".")
	}
	names := idx.LaravelNames(key.Kind, prefix)
	for _, name := range names {
		if len(list.Items) >= 200 {
			list.IsIncomplete = true
			break
		}
		text := strings.ReplaceAll(name, `\`, `\\`)
		quote := string(v.Src[start-1])
		text = strings.ReplaceAll(text, quote, `\`+quote)
		if quote == `"` {
			text = strings.ReplaceAll(text, "$", `\$`)
		}
		list.Items = append(list.Items, lsp.CompletionItem{
			Label: name, Kind: lsp.CompletionConstant, Detail: "Laravel · " + keyLabels[key.Kind],
			TextEdit: &lsp.TextEdit{Range: key.Range, NewText: text},
		})
	}
	return list
}

// While a quote is still unclosed, tree-sitter may only expose the
// helper's name inside an ERROR node. Never index these partial keys.
var partialKey = regexp.MustCompile(`(?i)(?:^|[^\w$>:\\])\\?(env|config|view|__|trans|trans_choice|route|to_route)\s*\(\s*['"]([^'"\r\n$]*)$`)

func LaravelCompletionKey(v document.View, idx *index.Index, pos lsp.Position) (index.LaravelKey, bool) {
	if key, ok := idx.LaravelKeyAt(v.URI, pos); ok {
		return key, !key.Declaration
	}
	if v.Root == nil || !v.Root.HasError() {
		return index.LaravelKey{}, false
	}
	off := v.Lines.OffsetFromPosition(pos, v.Encoding)
	start := v.Lines.OffsetFromPosition(lsp.Position{Line: pos.Line}, v.Encoding)
	m := partialKey.FindSubmatchIndex(v.Src[start:off])
	if m == nil {
		return index.LaravelKey{}, false
	}
	name := nodeAtOffset(v.Root, uint(start+m[2]))
	if name == nil || name.Kind() != "name" || findAncestorKind(name, "ERROR") == nil {
		return index.LaravelKey{}, false
	}
	kind := strings.ToLower(string(v.Src[start+m[2] : start+m[3]]))
	switch kind {
	case "__", "trans_choice":
		kind = "trans"
	case "to_route":
		kind = "route"
	}
	return index.LaravelKey{Kind: kind, Range: v.Lines.RangeFromBytes(uint(start+m[4]), uint(off), v.Encoding)}, true
}
