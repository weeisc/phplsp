package document

import (
	"testing"

	"github.com/weeisc/phplsp/internal/lsp"
)

func TestSnapshotSurvivesChangeAndClose(t *testing.T) {
	m, err := NewManager(EncodingUTF16)
	if err != nil {
		t.Fatal(err)
	}
	defer m.CloseAll()
	const uri = "file:///User.php"
	const src = "<?php class User {}"
	m.Open(uri, 1, src)
	snap, release := m.Snapshot(uri)
	defer release()
	buffers := m.OpenSnapshots()
	m.Change(uri, 2, []lsp.TextDocumentContentChangeEvent{{Range: &lsp.Range{Start: lsp.Position{Character: 12}, End: lsp.Position{Character: 16}}, Text: "Updated"}})
	m.Close(uri)
	if snap.Root.Utf8Text(snap.Src) != src || string(buffers[uri]) != src || snap.Version != 1 {
		t.Fatal("document edit mutated snapshot")
	}
}
