package document

import (
	"unicode/utf16"
	"unicode/utf8"

	tree_sitter "github.com/tree-sitter/go-tree-sitter"

	"github.com/weeisc/phplsp/internal/lsp"
)

// Encoding identifies how LSP character offsets within a line are measured.
type Encoding string

const (
	EncodingUTF16 Encoding = "utf-16"
	EncodingUTF8  Encoding = "utf-8"
)

// LineIndex maps between UTF-8 byte offsets and LSP (line, character) positions.
type LineIndex struct {
	src        []byte
	lineStarts []int // byte offset where each 0-based line begins
}

// NewLineIndex builds a line start table supporting LF, CRLF, and bare CR.
func NewLineIndex(src []byte) *LineIndex {
	starts := []int{0}
	for i := 0; i < len(src); i++ {
		switch src[i] {
		case '\n':
			starts = append(starts, i+1)
		case '\r':
			if i+1 < len(src) && src[i+1] == '\n' {
				i++
			}
			starts = append(starts, i+1)
		}
	}
	return &LineIndex{src: src, lineStarts: starts}
}

func (li *LineIndex) LineCount() int {
	return len(li.lineStarts)
}

// lineContentEnd returns the byte offset just before the line terminator (or EOF).
func (li *LineIndex) lineContentEnd(line int) int {
	var end int
	if line+1 < len(li.lineStarts) {
		end = li.lineStarts[line+1]
	} else {
		end = len(li.src)
	}
	if end > li.lineStarts[line] && li.src[end-1] == '\n' {
		end--
	}
	if end > li.lineStarts[line] && li.src[end-1] == '\r' {
		end--
	}
	return end
}

// OffsetFromPosition converts an LSP Position to a clamped UTF-8 byte offset.
func (li *LineIndex) OffsetFromPosition(pos lsp.Position, enc Encoding) int {
	line := int(pos.Line)
	if line < 0 {
		return 0
	}
	if line >= len(li.lineStarts) {
		return len(li.src)
	}
	start := li.lineStarts[line]
	end := li.lineContentEnd(line)
	if enc == EncodingUTF8 {
		off := start + int(pos.Character)
		if off > end {
			return end
		}
		return off
	}

	target := int(pos.Character)
	units := 0
	off := start
	for off < end && units < target {
		r, size := utf8.DecodeRune(li.src[off:end])
		w := utf16.RuneLen(r)
		if w < 0 {
			w = 1
		}
		if units+w > target {
			break
		}
		units += w
		off += size
	}
	return off
}

// PositionFromOffset converts a UTF-8 byte offset to an LSP Position.
func (li *LineIndex) PositionFromOffset(offset int, enc Encoding) lsp.Position {
	if offset <= 0 {
		return lsp.Position{Line: 0, Character: 0}
	}
	if offset > len(li.src) {
		offset = len(li.src)
	}

	// Binary search for the greatest lineStarts[i] <= offset.
	lo, hi := 0, len(li.lineStarts)-1
	for lo < hi {
		mid := (lo + hi + 1) / 2
		if li.lineStarts[mid] <= offset {
			lo = mid
		} else {
			hi = mid - 1
		}
	}
	lineStart := li.lineStarts[lo]
	if enc == EncodingUTF8 {
		return lsp.Position{
			Line:      uint32(lo),
			Character: uint32(offset - lineStart),
		}
	}

	units := uint32(0)
	off := lineStart
	for off < offset {
		r, size := utf8.DecodeRune(li.src[off:offset])
		w := utf16.RuneLen(r)
		if w < 0 {
			w = 1
		}
		units += uint32(w)
		off += size
	}
	return lsp.Position{
		Line:      uint32(lo),
		Character: units,
	}
}

// PointFromOffset converts a UTF-8 byte offset into a tree-sitter Point (row, byte column).
func (li *LineIndex) PointFromOffset(offset int) tree_sitter.Point {
	pos := li.PositionFromOffset(offset, EncodingUTF8)
	return tree_sitter.NewPoint(uint(pos.Line), uint(pos.Character))
}

// RangeFromBytes converts a [startByte, endByte) span into an LSP Range.
func (li *LineIndex) RangeFromBytes(startByte, endByte uint, enc Encoding) lsp.Range {
	return lsp.Range{
		Start: li.PositionFromOffset(int(startByte), enc),
		End:   li.PositionFromOffset(int(endByte), enc),
	}
}

// RangeFromNode returns the LSP Range covering a tree-sitter Node.
func (li *LineIndex) RangeFromNode(n *tree_sitter.Node, enc Encoding) lsp.Range {
	return li.RangeFromBytes(n.StartByte(), n.EndByte(), enc)
}

// AdvancePoint computes the ending Point after inserting text starting at start.
func AdvancePoint(start tree_sitter.Point, text []byte) tree_sitter.Point {
	row := start.Row
	col := start.Column
	for i := 0; i < len(text); i++ {
		switch text[i] {
		case '\n':
			row++
			col = 0
		case '\r':
			if i+1 < len(text) && text[i+1] == '\n' {
				i++
			}
			row++
			col = 0
		default:
			col++
		}
	}
	return tree_sitter.NewPoint(row, col)
}
