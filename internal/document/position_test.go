package document

import (
	"testing"

	tree_sitter "github.com/tree-sitter/go-tree-sitter"

	"github.com/weeisc/phplsp/internal/lsp"
)

func TestLineIndexUTF16AndCRLF(t *testing.T) {
	// Line 0: "<?php\r\n"
	// Line 1: "// 中文 😀 ok\n"  ('😀' is 4 UTF-8 bytes, 2 UTF-16 code units)
	// Line 2: "echo 1;"
	src := []byte("<?php\r\n// 中文 😀 ok\necho 1;")
	li := NewLineIndex(src)

	if got := li.LineCount(); got != 3 {
		t.Fatalf("LineCount = %d, want 3", got)
	}

	// Offset of "ok" on line 1.
	wantUTF16Char := uint32(len("// ") + 2 + 1 + 2 + 1) // "// " (3) + "中文" (2) + " " (1) + "😀" (2) + " " (1) = 9
	pos := lsp.Position{Line: 1, Character: wantUTF16Char}
	off := li.OffsetFromPosition(pos, EncodingUTF16)
	if got := string(src[off : off+2]); got != "ok" {
		t.Fatalf("OffsetFromPosition UTF-16 hit %q, want %q", got, "ok")
	}

	roundTrip := li.PositionFromOffset(off, EncodingUTF16)
	if roundTrip != pos {
		t.Fatalf("PositionFromOffset = %+v, want %+v", roundTrip, pos)
	}

	// UTF-8 offset of "ok" on line 1: "// "(3) + "中文"(6) + " "(1) + "😀"(4) + " "(1) = 15.
	utf8Pos := li.PositionFromOffset(off, EncodingUTF8)
	if utf8Pos.Line != 1 || utf8Pos.Character != 15 {
		t.Fatalf("PositionFromOffset UTF-8 = %+v, want {Line:1 Character:15}", utf8Pos)
	}

	// Line 2 start.
	line2Off := li.OffsetFromPosition(lsp.Position{Line: 2, Character: 0}, EncodingUTF16)
	if got := string(src[line2Off:]); got != "echo 1;" {
		t.Fatalf("line 2 text = %q, want %q", got, "echo 1;")
	}
}

func TestAdvancePoint(t *testing.T) {
	got := AdvancePoint(tree_sitter.NewPoint(2, 5), []byte("abc\r\nxy"))
	want := tree_sitter.NewPoint(3, 2)
	if got != want {
		t.Fatalf("AdvancePoint = %+v, want %+v", got, want)
	}
}
