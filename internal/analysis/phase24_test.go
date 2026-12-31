package analysis

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/weeisc/phplsp/internal/config"
	"github.com/weeisc/phplsp/internal/document"
	"github.com/weeisc/phplsp/internal/index"
	"github.com/weeisc/phplsp/internal/lsp"
)

func TestPhase24IncrementalTokens(t *testing.T) {
	const uri = "file:///Big.php"
	for _, enc := range []document.Encoding{document.EncodingUTF8, document.EncodingUTF16} {
		mgr, err := document.NewManager(enc)
		if err != nil {
			t.Fatal(err)
		}
		defer mgr.CloseAll()
		idx := index.New(config.Default(), enc)
		var src strings.Builder
		src.WriteString("<?php\nnamespace Demo;\nclass Big {\n")
		for i := 0; i < 600; i++ {
			fmt.Fprintf(&src, " public function method%d($a) { return $a->work($a); }\n", i)
		}
		src.WriteString(" public function pattern($a){ preg_match('/abc+/',$a); }\n}")
		mgr.Open(uri, 1, src.String())
		var cache TokenCache
		ctx := context.Background()
		for i, change := range []string{"", "/* TODO 中文😀 */\n", " // FIXME\n", " "} {
			if i > 0 {
				pos := lsp.Position{Line: 301, Character: 1}
				mgr.Change(uri, i+1, []lsp.TextDocumentContentChangeEvent{{Range: &lsp.Range{Start: pos, End: pos}, Text: change}})
			}
			mgr.WithDocument(uri, func(v document.View) {
				got, next := IncrementalTokens(ctx, v, idx, true, cache)
				if i > 0 && next.reused < 595 {
					t.Errorf("only %d chunks reused", next.reused)
				}
				if !slices.Equal(got.Data, DocumentTokens(ctx, v, idx, true).Data) {
					t.Fatal("incremental tokens diverged")
				}
				cache = next
			})
		}
		// Changing a function import can make an ordinary call a regex call.
		text := strings.Replace(src.String(), "class Big", "use function preg_match as matchIt;\nclass Big", 1)
		text = strings.Replace(text, "preg_match('/", "matchIt('/", 1)
		for _, s := range []string{text, strings.Replace(text, "preg_match as", "unrelated as", 1), text} {
			mgr.Open(uri, 5, s)
			mgr.WithDocument(uri, func(v document.View) {
				got, next := IncrementalTokens(ctx, v, idx, true, cache)
				if !slices.Equal(got.Data, DocumentTokens(ctx, v, idx, true).Data) {
					t.Error("stale function alias")
				}
				cache = next
			})
		}
	}
}

func TestPhase24LargeFunction(t *testing.T) {
	mgr, err := document.NewManager(document.EncodingUTF16)
	if err != nil {
		t.Fatal(err)
	}
	defer mgr.CloseAll()
	const uri = "file:///Long.php"
	src := "<?php\nfunction run($param) {\n" + strings.Repeat("$x = $param->get();\n", 2100) + "}"
	idx := index.New(config.Default(), document.EncodingUTF16)
	ctx := context.Background()
	var cache TokenCache
	for i, text := range []string{src, strings.Replace(src, "$x =", "$longName =", 1), strings.Replace(src, "run($param)", "run($other)", 1)} {
		mgr.Open(uri, i+1, text)
		mgr.WithDocument(uri, func(v document.View) {
			got, next := IncrementalTokens(ctx, v, idx, true, cache)
			if i == 1 && next.reused < 2099 {
				t.Errorf("only %d statements reused", next.reused)
			}
			if !slices.Equal(got.Data, DocumentTokens(ctx, v, idx, true).Data) {
				t.Errorf("stale parameter at version %d", i)
			}
			cache = next
		})
	}
}

func TestPhase24Format(t *testing.T) {
	for _, src := range []string{
		"<?php\n$x = Service::query()\n    ->where('a', 1)\n    ->get([\n        'id',\n    ]);\n",
		"<?php\ndeclare(strict_types=1);\nunset($x);",
		"<?php\n$x =\n    'abc'\n    . 'def';",
	} {
		withPHP(t, src, func(v document.View, _ *index.Index, _ func(string) lsp.Position) {
			if got := applyEdits(t, v, FormatPHP(context.Background(), v, lsp.FormattingOptions{InsertSpaces: true, TabSize: 4}, nil, "")); got != src {
				t.Errorf("unexpected change %q", got)
			}
		})
	}
	for _, tc := range []struct{ src, want string }{
		{`class Demo{public function run(?Foo $a,int $b=2):int{if($a!==null){return $b+1;}else{return -$b;}}}`,
			`class Demo
{
    public function run(?Foo $a, int $b = 2): int
    {
        if ($a !== null) {
            return $b + 1;
        } else {
            return -$b;
        }
    }
}`},
		{`$callback=fn(A&B $x,?int &$n)=>$x?->sum($n,...$args)??0;`, `$callback = fn(A&B $x, ?int &$n) => $x?->sum($n, ...$args) ?? 0;`},
		{`for($i=0;$i<3;$i++){$a[$i]=$i*-2;}`, "for ($i = 0; $i < 3; $i++) {\n    $a[$i] = $i * -2;\n}"},
		{`$x='😀 保 持 ;  ='; //  保留  文本`, `$x = '😀 保 持 ;  ='; //  保留  文本`},
		{`$x=$a + +$b - -$c;`, `$x = $a + +$b - -$c;`},
		{`$x=$v?true:false;`, `$x = $v ? true : false;`},
		{`$x=$v?:$n;`, `$x = $v ?: $n;`},
		{`$x=;`, `$x=;`},
		{`?> <div>Hi</div> <?php $x=1;`, `?> <div>Hi</div> <?php $x=1;`},
	} {
		before := "<?php\n" + tc.src
		opt := lsp.FormattingOptions{TabSize: 4, InsertSpaces: true}
		withPHP(t, before, func(v document.View, _ *index.Index, _ func(string) lsp.Position) {
			got := applyEdits(t, v, FormatPHP(context.Background(), v, opt, nil, ""))
			if got != "<?php\n"+tc.want {
				t.Errorf("got %q want %q", got, tc.want)
			}
			withPHP(t, got, func(v document.View, _ *index.Index, _ func(string) lsp.Position) {
				if len(FormatPHP(context.Background(), v, opt, nil, "")) != 0 {
					t.Error("unstable", got)
				}
			})
		})
	}
}

func TestPhase24OnType(t *testing.T) {
	for _, tc := range []struct{ src, ch, want string }{
		{"// {\n", "\n", "// {\n"},
		{"if ($ok) {\n", "\n", "if ($ok) {\n\t"},
		{"$a=1; // ;", ";", "$a=1; // ;"},
		{"$a=1; // }", "}", "$a=1; // }"},
		{"$s=';';", ";", "$s = ';';"},
		{"if($ok){\n$a=1;\n    }", "}", "if($ok){\n$a=1;\n}"},
		{"$a=1;", "}", "$a=1;"},
		{"$a=1;", ":", "$a=1;"},
		{"$a = 'literal {\n\nending';", "\n", "$a = 'literal {\n\nending';"},
	} {
		withPHP(t, "<?php\n"+tc.src, func(v document.View, _ *index.Index, _ func(string) lsp.Position) {
			at := len(v.Src)
			if i := strings.Index(tc.src, "\n\n"); i >= 0 {
				at = len("<?php\n") + i + 1
			}
			pos := v.Lines.PositionFromOffset(at, v.Encoding)
			got := applyEdits(t, v, FormatPHP(context.Background(), v, lsp.FormattingOptions{}, &lsp.Range{Start: pos, End: pos}, tc.ch))
			if got != "<?php\n"+tc.want {
				t.Errorf("got %q want %q", got, tc.want)
			}
		})
	}
}

func TestPhase24FormatBoundaries(t *testing.T) {
	ctx := context.Background()
	const heredoc = "<<<'END'\r\n  a ; {  \r\n  END;"
	opt := lsp.FormattingOptions{InsertFinalNewline: true, TrimTrailingWhitespace: true, TrimFinalNewlines: true}
	for _, tc := range []struct{ src, want string }{
		{"if($ok){$x=" + heredoc + "}   ", "if ($ok) {\r\n\t$x = " + heredoc + "\r\n}\r\n"},
		{"$x=1;$n=__LINE__;\r\n\r\n", "$x = 1; $n = __LINE__;\r\n"},
		{"$x=1; __halt_compiler();payload", "$x=1; __halt_compiler();payload"},
		{"$x='?>';", "$x = '?>';\r\n"},
		{"if($a){ ?>x<?php $x=1;}", "if($a){ ?>x<?php $x=1;}"},
		{"$x=1; ?>", "$x = 1; ?>"},
	} {
		withPHP(t, "<?php\r\n"+tc.src, func(v document.View, _ *index.Index, _ func(string) lsp.Position) {
			got := applyEdits(t, v, FormatPHP(ctx, v, opt, nil, ""))
			if got != "<?php\r\n"+tc.want {
				t.Errorf("got %q want %q", got, tc.want)
			}
		})
	}
	const prefix = "<?php\n$b='😀';\n"
	const suffix = "$z=0;\n"
	src := prefix + strings.Repeat("$x=2;\n", 100) + suffix
	withPHP(t, src, func(v document.View, _ *index.Index, _ func(string) lsp.Position) {
		r := lsp.Range{Start: lsp.Position{Line: 2}, End: lsp.Position{Line: 102}}
		edits := FormatPHP(ctx, v, opt, &r, "")
		if len(edits) != 1 || applyEdits(t, v, edits) != prefix+strings.Repeat("$x = 2;\n", 100)+suffix {
			t.Errorf("bad batch edit (%d)", len(edits))
		}
		r.End = r.Start
		if len(FormatPHP(ctx, v, opt, &r, "")) != 0 {
			t.Error("edited empty selection")
		}
		cancelled, cancel := context.WithCancel(ctx)
		cancel()
		if len(FormatPHP(cancelled, v, opt, nil, "")) != 0 {
			t.Error("edited after cancellation")
		}
	})
}
