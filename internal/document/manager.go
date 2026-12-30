package document

import (
	"fmt"
	"net/url"
	"path/filepath"
	"runtime"
	"strings"
	"sync"

	tree_sitter "github.com/tree-sitter/go-tree-sitter"
	tree_sitter_php "github.com/tree-sitter/tree-sitter-php/bindings/go"

	"github.com/weeisc/phplsp/internal/lsp"
)

// NormalizeURI canonicalizes file URIs (notably Windows drive letter casing and separators)
// so lookup keys stay consistent across LSP requests.
func NormalizeURI(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || !strings.EqualFold(u.Scheme, "file") {
		return raw
	}
	p := u.Path
	if runtime.GOOS == "windows" && len(p) >= 3 && p[0] == '/' && p[2] == ':' {
		drive := strings.ToLower(string(p[1]))
		rest := filepath.ToSlash(p[2:])
		u.Scheme = "file"
		u.Path = "/" + drive + rest
		u.RawPath = ""
		return u.String()
	}
	return u.String()
}

type docEntry struct {
	uri     string
	version int
	src     []byte
	lines   *LineIndex
	tree    *tree_sitter.Tree
}

// Manager holds open documents and performs incremental tree-sitter-php parsing.
// All access to the underlying C Parser and Trees is serialized by mu.
type Manager struct {
	mu       sync.Mutex
	encoding Encoding
	parser   *tree_sitter.Parser
	docs     map[string]*docEntry
}

func NewManager(enc Encoding) (*Manager, error) {
	if enc == "" {
		enc = EncodingUTF16
	}
	parser := tree_sitter.NewParser()
	lang := tree_sitter.NewLanguage(tree_sitter_php.LanguagePHP())
	if err := parser.SetLanguage(lang); err != nil {
		parser.Close()
		return nil, fmt.Errorf("set PHP language: %w", err)
	}
	return &Manager{
		encoding: enc,
		parser:   parser,
		docs:     make(map[string]*docEntry),
	}, nil
}

func (m *Manager) SetEncoding(enc Encoding) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if enc == EncodingUTF8 || enc == EncodingUTF16 {
		m.encoding = enc
	}
}

func (m *Manager) Encoding() Encoding {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.encoding
}

func (m *Manager) CloseAll() {
	m.mu.Lock()
	defer m.mu.Unlock()
	for k, d := range m.docs {
		if d.tree != nil {
			d.tree.Close()
			d.tree = nil
		}
		delete(m.docs, k)
	}
	if m.parser != nil {
		m.parser.Close()
		m.parser = nil
	}
}

func (m *Manager) Open(uri string, version int, text string) {
	key := NormalizeURI(uri)
	src := []byte(text)

	m.mu.Lock()
	defer m.mu.Unlock()

	if prev, ok := m.docs[key]; ok && prev.tree != nil {
		prev.tree.Close()
	}

	tree := m.parser.Parse(src, nil)
	m.docs[key] = &docEntry{
		uri:     uri,
		version: version,
		src:     src,
		lines:   NewLineIndex(src),
		tree:    tree,
	}
}

func (m *Manager) Change(uri string, version int, changes []lsp.TextDocumentContentChangeEvent) bool {
	key := NormalizeURI(uri)

	m.mu.Lock()
	defer m.mu.Unlock()

	d, ok := m.docs[key]
	if !ok {
		return false
	}

	for _, ch := range changes {
		if ch.Range == nil {
			d.src = []byte(ch.Text)
			d.lines = NewLineIndex(d.src)
			if d.tree != nil {
				d.tree.Close()
				d.tree = nil
			}
			continue
		}

		startByte := d.lines.OffsetFromPosition(ch.Range.Start, m.encoding)
		oldEndByte := d.lines.OffsetFromPosition(ch.Range.End, m.encoding)
		if oldEndByte < startByte {
			oldEndByte = startByte
		}
		startPoint := d.lines.PointFromOffset(startByte)
		oldEndPoint := d.lines.PointFromOffset(oldEndByte)

		replacement := []byte(ch.Text)
		newEndByte := startByte + len(replacement)
		newEndPoint := AdvancePoint(startPoint, replacement)

		next := make([]byte, 0, len(d.src)-(oldEndByte-startByte)+len(replacement))
		next = append(next, d.src[:startByte]...)
		next = append(next, replacement...)
		next = append(next, d.src[oldEndByte:]...)
		d.src = next
		d.lines = NewLineIndex(d.src)

		if d.tree != nil {
			d.tree.Edit(&tree_sitter.InputEdit{
				StartByte:      uint(startByte),
				OldEndByte:     uint(oldEndByte),
				NewEndByte:     uint(newEndByte),
				StartPosition:  startPoint,
				OldEndPosition: oldEndPoint,
				NewEndPosition: newEndPoint,
			})
		}
	}

	oldTree := d.tree
	d.tree = m.parser.Parse(d.src, oldTree)
	if oldTree != nil {
		oldTree.Close()
	}
	d.version = version
	return true
}

func (m *Manager) Close(uri string) bool {
	key := NormalizeURI(uri)

	m.mu.Lock()
	defer m.mu.Unlock()

	d, ok := m.docs[key]
	if !ok {
		return false
	}
	if d.tree != nil {
		d.tree.Close()
		d.tree = nil
	}
	delete(m.docs, key)
	return true
}

func (m *Manager) IsOpen(uri string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	_, ok := m.docs[NormalizeURI(uri)]
	return ok
}

// Snapshot clones tree ownership for background analysis. Change always
// allocates fresh source and line index objects before editing the live tree.
func (m *Manager) Snapshot(uri string) (View, func()) {
	m.mu.Lock()
	defer m.mu.Unlock()
	d := m.docs[NormalizeURI(uri)]
	if d == nil || d.tree == nil {
		return View{}, func() {}
	}
	tree := d.tree.Clone()
	return View{URI: d.uri, Version: d.version, Src: d.src, Lines: d.lines, Encoding: m.encoding, Root: tree.RootNode()}, tree.Close
}

// OpenSnapshots returns immutable views of all currently open document buffers keyed by normalized URI.
func (m *Manager) OpenSnapshots() map[string][]byte {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make(map[string][]byte, len(m.docs))
	for k, d := range m.docs {
		out[k] = d.src
	}
	return out
}

// View exposes a synchronized read-only view of an open document.
type View struct {
	URI      string
	Version  int
	Src      []byte
	Lines    *LineIndex
	Encoding Encoding
	Root     *tree_sitter.Node
}

// WithDocument invokes fn while holding the manager lock so tree-sitter nodes
// remain valid for the duration of the callback.
func (m *Manager) WithDocument(uri string, fn func(v View)) bool {
	key := NormalizeURI(uri)

	m.mu.Lock()
	defer m.mu.Unlock()

	d, ok := m.docs[key]
	if !ok || d.tree == nil {
		return false
	}
	fn(View{
		URI:      d.uri,
		Version:  d.version,
		Src:      d.src,
		Lines:    d.lines,
		Encoding: m.encoding,
		Root:     d.tree.RootNode(),
	})
	return true
}
