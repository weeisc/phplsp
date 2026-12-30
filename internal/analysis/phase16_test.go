package analysis

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/weeisc/phplsp/internal/config"
	"github.com/weeisc/phplsp/internal/document"
	"github.com/weeisc/phplsp/internal/index"
	"github.com/weeisc/phplsp/internal/lsp"
)

func selectedActions(v document.View, idx *index.Index, r lsp.Range, kind string) []lsp.CodeAction {
	p := lsp.CodeActionParams{Range: r}
	p.Context.Only = []string{kind}
	return CodeActions(context.Background(), v, idx, p, config.PHP82)
}

func TestPhase16Implement(t *testing.T) {
	src := `<?php
namespace Domain;
class Product {}
interface Store {
 public function save(Product &$value, ?int $id = null): self;
 public static function many(Product ...$items): array;
}
abstract class ParentStore implements Store {
 abstract protected function lookup(string $key): ?Product;
}
namespace App;
trait Ready { public static function many(\Domain\Product ...$items): array {return [];} }
class Disk extends \Domain\ParentStore {
    use Ready;
}
`
	withPHP(t, src, func(v document.View, idx *index.Index, pos func(string) lsp.Position) {
		acts := actionsAt(v, idx, pos("class Dis"), "quickfix")
		if len(acts) != 1 {
			t.Fatalf("missing implementation %+v", acts)
		}
		updated := applyEdits(t, v, acts[0].Edit.Changes[v.URI])
		for _, want := range []string{`public function save(\Domain\Product &$value, ?int $id = null): \Domain\Store`, `protected function lookup(string $key): ?\Domain\Product`, `throw new \LogicException`} {
			if !strings.Contains(updated, want) {
				t.Errorf("missing %s in %s", want, updated)
			}
		}
		if strings.Count(updated, "function many") != 2 {
			t.Fatal(updated)
		}
		withPHP(t, updated, func(v document.View, idx *index.Index, pos func(string) lsp.Position) {
			if v.Root.HasError() || len(actionsAt(v, idx, pos("class Dis"), "quickfix")) != 0 {
				t.Error(updated)
			}
			for _, d := range SemanticDiagnostics(v, idx, config.PHP82) {
				if d.Code == "php-abstract-method-missing" || d.Code == "php-override-incompatible" {
					t.Error(d)
				}
			}
		})
	})
}

func TestPhase16LocalActions(t *testing.T) {
	src := strings.ReplaceAll(`<?php
namespace Demo;
class Worker {
    private readonly int $id;
    public function __construct(int $id = 1) {
        $this->id = $id;
    }
    public function do_work(?string $text, int ...$values): ?string {
        $sum = array_sum($values);
        $total = $sum + $this->id;
        return $text . $total;
    }
}
`, "\n", "\r\n")
	withPHP(t, src, func(v document.View, idx *index.Index, pos func(string) lsp.Position) {
		for _, tc := range []struct {
			marker, last, kind string
			want               []string
		}{
			{"__construct(int $i", "", "refactor.rewrite.promote", []string{"__construct(private readonly int $id = 1)"}},
			{"public function do_", "", "refactor.rewrite.phpdoc", []string{"@param string|null $text", "@param int ...$values", "@return string|null"}},
			{"$sum = array_sum($values);", "$total = $sum + $this->id;", "refactor.extract.function", []string{"$this->extractedMethod($values)", "private function extractedMethod($values)", "return "}},
			{"class Work", "", "refactor.extract.interface", nil},
			{"function do_w", "", "refactor.rewrite.psr", nil},
		} {
			r := lsp.Range{Start: pos(tc.marker), End: pos(tc.marker)}
			if tc.last != "" {
				r.Start.Character = 8
				r.End = pos(tc.last)
			}
			a := selectedActions(v, idx, r, tc.kind)
			if len(a) != 1 {
				t.Errorf("%s missing action %+v", tc.kind, a)
				continue
			}
			if tc.want == nil {
				continue
			}
			updated := applyEdits(t, v, a[0].Edit.Changes[v.URI])
			for _, w := range tc.want {
				if !strings.Contains(updated, w) {
					t.Errorf("%s missing %s: %s", tc.kind, w, updated)
				}
			}
			if strings.Contains(strings.ReplaceAll(updated, "\r\n", ""), "\n") {
				t.Error("mixed line endings")
			}
			if strings.HasSuffix(tc.kind, "promote") && (strings.Contains(updated, "$this->id =") || strings.Contains(updated, "$id;")) {
				t.Error(updated)
			}
			withPHP(t, updated, func(after document.View, _ *index.Index, _ func(string) lsp.Position) {
				if after.Root.HasError() {
					t.Error(updated)
				}
			})
		}
	})
}

func TestPhase16UnsafeCases(t *testing.T) {
	src := `<?php
interface A { function act(string $a): int; }
interface B { function act(int $a): string; }
class Conflict implements A,B {}
class ProtectedData {
 private $value;
 function __construct(string $value) { $this->value=$value; }
 /** @return int */
 function existing(): int { return 1; }
 function unsafe($a) {
     if ($a) { return 2; }
     ++$a;
 }
}
`
	withPHP(t, src, func(v document.View, idx *index.Index, pos func(string) lsp.Position) {
		for _, tc := range [][2]string{{"class Conf", "quickfix"}, {"__construct(string $v", "refactor.rewrite.promote"}, {"function exist", "refactor.rewrite.phpdoc"}} {
			if a := actionsAt(v, idx, pos(tc[0]), tc[1]); len(a) != 0 {
				t.Error(tc, a)
			}
		}
		for _, selection := range []string{"if ($a) { return 2; }", "++$a;", "$a) { return"} {
			r := lsp.Range{Start: pos(selection), End: pos(selection)}
			r.Start.Character -= uint32(len(selection))
			if a := selectedActions(v, idx, r, "refactor.extract"); len(a) != 0 {
				t.Error(selection, a)
			}
		}
	})
}

func TestPhase16PSR(t *testing.T) {
	src := `<?php
class Example {
 const maxItems = 5;
 public function process_orders(){return self::maxItems;}
 public function callIt(){return $this->process_orders();}
}`
	withPHP(t, src, func(v document.View, idx *index.Index, pos func(string) lsp.Position) {
		for _, tc := range [][2]string{{"const max", "MAX_ITEMS"}, {"function process_", "processOrders"}} {
			a := actionsAt(v, idx, pos(tc[0]), "refactor.rewrite.psr")
			if len(a) != 1 || a[0].Data == nil {
				t.Errorf("missing PSR action %s", tc[0])
				continue
			}
			d := *a[0].Data
			edit, err := ResolvePSR(context.Background(), v, idx, d, "", nil)
			if err != nil {
				t.Error(err)
				continue
			}
			if got := applyEdits(t, v, edit.Changes[v.URI]); strings.Count(got, tc[1]) != 2 {
				t.Errorf("wrong rename %s", got)
			}
			d.Version++
			if _, err := ResolvePSR(context.Background(), v, idx, d, "", nil); err == nil {
				t.Error("stale rename accepted")
			}
		}
	})
}
func TestPhase16PromoteAfterConstructor(t *testing.T) {
	withPHP(t, "<?php class Data { function __construct(int $x){ $this->x=$x; } private int $x; }", func(v document.View, idx *index.Index, pos func(string) lsp.Position) {
		if len(actionsAt(v, idx, pos("private int $x"), "refactor.rewrite.promote")) != 1 {
			t.Error("missed property declared after constructor")
		}
	})
}

func TestPhase16DocBody(t *testing.T) {
	withPHP(t, `<?php
function work() { /* return 1 */ $callback = function(){return 42;}; return; }
function fetch() { RETURN 3; }
function stream() { YIELD 1; }
`, func(v document.View, idx *index.Index, pos func(string) lsp.Position) {
		for _, tc := range [][2]string{{"function work", "void"}, {"function fetch", "mixed"}, {"function stream", "\\Generator"}} {
			a := actionsAt(v, idx, pos(tc[0]), "refactor.rewrite.phpdoc")
			if len(a) != 1 || !strings.Contains(a[0].Edit.Changes[v.URI][0].NewText, "@return "+tc[1]) {
				t.Errorf("wrong PHPDoc for %s", tc[0])
			}
		}
	})
}

func TestPhase16ExtractStaticAndFunction(t *testing.T) {
	withPHP(t, `<?php
function extractedFunction() {}
function increase(int $x) { return $x + 3; }
class Counter {
    public static function half(int $y) { return $y / 2; }
    public function unsafe(&$x) { $x = 1; $x = 2; }
}
`, func(v document.View, idx *index.Index, pos func(string) lsp.Position) {
		for _, tc := range [][2]string{{"$x + 3", "return extractedFunction2($x);"}, {"return $y / 2;", "return self::extractedMethod($y);"}, {"$x = 1; $x = 2;", ""}} {
			r := lsp.Range{Start: pos(tc[0]), End: pos(tc[0])}
			r.Start.Character -= uint32(len(tc[0]))
			a := selectedActions(v, idx, r, "refactor.extract.function")
			if tc[1] == "" {
				if len(a) > 0 {
					t.Error("extracted writes to reference parameter")
				}
				continue
			}
			if len(a) != 1 || !strings.Contains(applyEdits(t, v, a[0].Edit.Changes[v.URI]), tc[1]) {
				t.Error(tc)
			}
		}
	})
}

func TestPhase16PSRFileRename(t *testing.T) {
	mgr, err := document.NewManager(document.EncodingUTF16)
	if err != nil {
		t.Fatal(err)
	}
	defer mgr.CloseAll()
	idx := index.New(config.Default(), document.EncodingUTF16)
	dir := t.TempDir()
	uri := config.PathToURI(filepath.Join(dir, "test_case.php"))
	dest := config.PathToURI(filepath.Join(dir, "TestCase.php"))
	src := "<?php class test_case {} function build(){return new test_case();}"
	mgr.Open(uri, 1, src)
	mgr.WithDocument(uri, func(v document.View) {
		idx.UpdateDocument(v)
		propose := func() []lsp.CodeAction { return actionsAt(v, idx, lsp.Position{Character: 14}, "refactor.rewrite.psr") }
		a := propose()
		if len(a) != 1 {
			t.Fatal(a)
		}
		e, err := ResolvePSR(context.Background(), v, idx, *a[0].Data, dir, map[string][]byte{document.NormalizeURI(uri): v.Src})
		if err != nil {
			t.Fatal(err)
		}
		changes := e.DocumentChanges
		if len(changes) != 2 || changes[0].(map[string]any)["kind"] != "rename" {
			t.Fatal(changes)
		}
		update := changes[1].(map[string]any)
		if update["textDocument"].(map[string]any)["uri"] != dest || len(update["edits"].([]lsp.TextEdit)) != 2 {
			t.Fatal(changes)
		}
		if err := os.WriteFile(filepath.Join(dir, "TestCase.php"), []byte("existing"), 0600); err != nil {
			t.Fatal(err)
		}
		if len(propose()) != 0 {
			t.Error("offered to overwrite existing target")
		}
	})
}
