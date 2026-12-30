package analysis

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	tree_sitter "github.com/tree-sitter/go-tree-sitter"

	"github.com/weeisc/phplsp/internal/config"
	"github.com/weeisc/phplsp/internal/document"
	"github.com/weeisc/phplsp/internal/index"
	"github.com/weeisc/phplsp/internal/lsp"
)

var psrIdentifier = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]*$`)
var psrBoundary = regexp.MustCompile(`([a-z0-9])([A-Z])`)

func psrName(sym *index.Symbol) string {
	raw := sym.Name
	if !psrIdentifier.MatchString(raw) || strings.HasSuffix(raw, "_") {
		return ""
	}
	switch sym.Kind {
	case lsp.SymbolConstant:
		if !strings.Contains(sym.FQN, "::") {
			return ""
		}
		return strings.ToUpper(psrBoundary.ReplaceAllString(raw, "${1}_${2}"))
	case lsp.SymbolClass, lsp.SymbolInterface, lsp.SymbolEnum, lsp.SymbolMethod:
	default:
		return ""
	}
	parts := strings.FieldsFunc(raw, func(r rune) bool { return r == '_' })
	for i, part := range parts {
		if len(parts) > 1 && strings.ToUpper(part) == part {
			part = strings.ToLower(part)
		}
		if i == 0 && sym.Kind == lsp.SymbolMethod {
			end := 1
			for end < len(part) && part[end] >= 'A' && part[end] <= 'Z' {
				end++
			}
			if end > 1 && end < len(part) {
				end--
			}
			parts[i] = strings.ToLower(part[:end]) + part[end:]
		} else {
			parts[i] = strings.ToUpper(part[:1]) + part[1:]
		}
	}
	return strings.Join(parts, "")
}

func psrAction(v document.View, idx *index.Index, n *tree_sitter.Node, off uint) *lsp.CodeAction {
	name := n.ChildByFieldName("name")
	if n.Kind() == "const_declaration" {
		el := findAncestorKind(nodeAtOffset(v.Root, off), "const_element")
		if el == nil {
			return nil
		}
		name = el.NamedChild(0)
	}
	if name == nil || off < name.StartByte() || off > name.EndByte() {
		return nil
	}
	pos := v.Lines.PositionFromOffset(int(name.StartByte()), v.Encoding)
	sym, _ := resolveAtPosition(v, idx, pos)
	if sym == nil || sym.Virtual || sym.IsBuiltin || sym.SelectionRange.Start != pos || document.NormalizeURI(sym.URI) != document.NormalizeURI(v.URI) {
		return nil
	}
	proposed := psrName(sym)
	if proposed == "" || proposed == sym.Name || !validName(sym, proposed) || nameConflict(idx, sym, proposed) {
		return nil
	}
	title := "Fix PSR name: " + sym.Name + " → " + proposed
	if isTypeSymbol(sym) {
		path, _ := config.URIToPath(v.URI)
		if filepath.Base(path) == sym.Name+".php" && !strings.EqualFold(proposed, sym.Name) {
			if _, err := os.Lstat(filepath.Join(filepath.Dir(path), proposed+".php")); !os.IsNotExist(err) {
				return nil
			}
			title += " (rename file too)"
		}
	}
	return &lsp.CodeAction{Kind: "refactor.rewrite.psr", Title: title, Data: &lsp.RefactorData{URI: v.URI, Position: pos, Version: v.Version, NewName: proposed}}
}

func ResolvePSR(ctx context.Context, v document.View, idx *index.Index, d lsp.RefactorData, root string, open map[string][]byte) (*lsp.WorkspaceEdit, error) {
	off := uint(v.Lines.OffsetFromPosition(d.Position, v.Encoding))
	decl := declarationAt(v, off)
	if decl == nil || d.Version != v.Version || d.URI != v.URI {
		return nil, errors.New("Declaration changed")
	}
	a := psrAction(v, idx, decl, off)
	if a == nil || *a.Data != d {
		return nil, errors.New("PSR rename unavailable or name conflicts")
	}
	edit, err := Rename(ctx, v, idx, d.Position, d.NewName, root, open)
	if err != nil {
		return nil, err
	}
	sym, _ := resolveAtPosition(v, idx, d.Position)
	path, _ := config.URIToPath(v.URI)
	if isTypeSymbol(sym) && filepath.Base(path) == sym.Name+".php" && !strings.EqualFold(d.NewName, sym.Name) {
		dest := config.PathToURI(filepath.Join(filepath.Dir(path), d.NewName+".php"))
		if _, opened := open[document.NormalizeURI(dest)]; opened {
			return nil, errors.New("Target file is already open")
		}
		// VS Code applies resource operations before text changes. Address the
		// moved document by its new URI in both the editor and LSP clients.
		edit.DocumentChanges = append(edit.DocumentChanges, map[string]any{"kind": "rename", "oldUri": v.URI, "newUri": dest})
		for uri, edits := range edit.Changes {
			if document.NormalizeURI(uri) == document.NormalizeURI(v.URI) {
				uri = dest
			}
			edit.DocumentChanges = append(edit.DocumentChanges, documentEdit(uri, nil, edits))
		}
		edit.Changes = nil
	}
	return edit, nil
}
