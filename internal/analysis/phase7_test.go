package analysis

import (
	"context"
	"sort"
	"strings"
	"testing"

	"github.com/weeisc/phplsp/internal/config"
	"github.com/weeisc/phplsp/internal/document"
	"github.com/weeisc/phplsp/internal/index"
	"github.com/weeisc/phplsp/internal/lsp"
)

func TestMixedGroupImports(t *testing.T) {
	withPHP(t, `<?php
namespace A;
use P\Q as V, P\R;
use P\{C, D as E, function foo, const K};
use function X\bar;
use const X\FLAG;
#[V]
class B extends C implements E {
    use R;
    #[\Override] public function hello(V $v): V {
        $v->bar(K);
        return new V();
    }
}
bar(FLAG);
\A\foo();
`, func(v document.View, idx *index.Index, pos func(string) lsp.Position) {
		d := ImportDiagnostics(v)
		if len(d) != 1 || !strings.Contains(d[0].Message, "foo") {
			t.Fatalf("unexpected imports %+v", d)
		}
		a := actionsAt(v, idx, pos("function foo"), "quickfix")
		if len(a) != 1 {
			t.Fatalf("got %+v", a)
		}
		fixed := applyEdits(t, v, a[0].Edit.Changes[v.URI])
		if !strings.Contains(fixed, `use P\{C, D as E, const K};`) {
			t.Fatal(fixed)
		}
	})
}

func applyEdits(t *testing.T, v document.View, edits []lsp.TextEdit) string {
	t.Helper()
	offset := func(p lsp.Position) int { return v.Lines.OffsetFromPosition(p, v.Encoding) }
	sort.Slice(edits, func(i, j int) bool { return offset(edits[i].Range.Start) > offset(edits[j].Range.Start) })
	src := string(v.Src)
	limit := len(src)
	for _, e := range edits {
		a, b := offset(e.Range.Start), offset(e.Range.End)
		if b > limit || b < a {
			t.Fatalf("overlapping edits %+v", edits)
		}
		src = src[:a] + e.NewText + src[b:]
		limit = a
	}
	return src
}

func actionsAt(v document.View, idx *index.Index, pos lsp.Position, kind string) []lsp.CodeAction {
	p := lsp.CodeActionParams{Range: lsp.Range{Start: pos, End: pos}}
	p.Context.Only = []string{kind}
	return CodeActions(context.Background(), v, idx, p, config.PHP83)
}

func TestOrganizeImports(t *testing.T) {
	src := strings.ReplaceAll(`<?php
namespace App;
use Lib\{A, B, C, D, E, F};
use Lib\Unused;
use Lib\Thing as T;
use Lib\Doc;
use function Lib\dead;
use const Lib\K;
use Lib\Flag; // preserve
/** @return Doc */
function run(B $b, E $e): T { $b->dead(); return new T(); }
namespace Other;
use Lib\B;
new \Lib\B();
`, "\n", "\r\n")
	withPHP(t, src, func(v document.View, idx *index.Index, pos func(string) lsp.Position) {
		for _, kind := range []string{"source.organizeImports", "source.fixAll"} {
			actions := actionsAt(v, idx, pos("namespace App"), kind)
			if len(actions) != 1 || !strings.HasPrefix(actions[0].Kind, kind) {
				t.Fatalf("actions %+v", actions)
			}
			result := applyEdits(t, v, actions[0].Edit.Changes[v.URI])
			for _, want := range []string{"use Lib\\{B, E};\r\n", "use Lib\\Thing as T;", "use Lib\\Doc;", "// preserve", "new \\Lib\\B();"} {
				if !strings.Contains(result, want) {
					t.Fatalf("missing %s in %s", want, result)
				}
			}
			if strings.Count(result, "use ") != 3 {
				t.Fatalf("unexpected import in %s", result)
			}
			withPHP(t, result, func(v document.View, idx *index.Index, pos func(string) lsp.Position) {
				if v.Root.HasError() || len(ImportDiagnostics(v)) != 0 || len(actionsAt(v, idx, pos("namespace App"), kind)) != 0 {
					t.Fatal("cleanup was not idempotent")
				}
			})
		}
	})
}

func TestQuickFixImportAndOverride(t *testing.T) {
	src := `<?php
namespace Lib { class Model {} }
namespace App {
    class ParentClass {}
    class Child extends ParentClass {
        #[Example]
        #[\Override]
        function typo(): Model { return new Model(); }
    }
}
`
	withPHP(t, src, func(v document.View, idx *index.Index, pos func(string) lsp.Position) {
		for _, tt := range []struct{ marker, expected string }{{"new Mod", "use Lib\\Model;"}, {"function typ", "#[Example]"}} {
			actions := actionsAt(v, idx, pos(tt.marker), "quickfix")
			if len(actions) != 1 {
				t.Fatalf("no fix for %s: %+v", tt.marker, actions)
			}
			fixed := applyEdits(t, v, actions[0].Edit.Changes[v.URI])
			if !strings.Contains(fixed, tt.expected) || (tt.marker == "function typ" && strings.Contains(fixed, "Override")) {
				t.Fatal(fixed)
			}
			withPHP(t, fixed, func(v document.View, idx *index.Index, pos func(string) lsp.Position) {
				if v.Root.HasError() || len(actionsAt(v, idx, pos(tt.marker), "quickfix")) > 0 {
					t.Fatal(fixed)
				}
			})
		}
	})
}

func TestImplementationsAndContractRename(t *testing.T) {
	src := `<?php
interface Contract { function send(); }
interface Extended extends Contract {}
abstract class Base implements Extended { abstract public function send(); }
class Mail extends Base { public function send() {} }
class MoreMail extends Mail {}
trait Transport { public function send() {} }
class Chat implements Contract { use Transport; }
class Other { public function send() {} }
function run(Contract $c, Mail $m, Other $other) {
    $c->send(); $m->send(); $other->send();
}
`
	withPHP(t, src, func(v document.View, idx *index.Index, pos func(string) lsp.Position) {
		ctx := context.Background()
		if got := Implementations(ctx, v, idx, pos("interface Cont")); len(got) != 3 {
			t.Errorf("classes %+v", got)
		}
		if got := Implementations(ctx, v, idx, pos("$c->se")); len(got) != 2 {
			t.Errorf("methods %+v", got)
		}
		edit, err := Rename(ctx, v, idx, pos("$c->se"), "deliver", "", nil)
		if err != nil {
			t.Fatal(err)
		}
		fixed := applyEdits(t, v, edit.Changes[v.URI])
		if strings.Count(fixed, "deliver()") != 6 || strings.Count(fixed, "send()") != 2 || !strings.Contains(fixed, "$other->send()") {
			t.Fatal(fixed)
		}
	})
}

func TestRenameScopesAndConflicts(t *testing.T) {
	src := `<?php
namespace Lib;
class User { public string $name; public function greet() {} public function taken() {} }
namespace App;
use Lib\User as Person;
class Other {public string $name;}
function run(Person $p, Other $other) {
    $msg = '😀'; $p->name = $msg; $other->name = "msg";
    $fn = function($msg) {return $msg;};
    $p->greet(); strlen($msg);
    return new \Lib\User();
}
`
	withPHP(t, src, func(v document.View, idx *index.Index, pos func(string) lsp.Position) {
		rename := func(marker, name string) (*lsp.WorkspaceEdit, error) {
			return Rename(context.Background(), v, idx, pos(marker), name, "", nil)
		}
		for _, tt := range []struct {
			marker, name, old, replacement string
			count                          int
		}{
			{"class Us", "Member", "User", "Member", 3},
			{"$p->na", "$label", "name", "label", 2},
			{"$msg = '😀'; $p->name = $ms", "message", "$msg", "$message", 3},
		} {
			edit, err := rename(tt.marker, tt.name)
			if err != nil {
				t.Fatal(err)
			}
			fixed := applyEdits(t, v, edit.Changes[v.URI])
			if strings.Count(fixed, tt.replacement) != tt.count || strings.Count(fixed, tt.old) != strings.Count(src, tt.old)-tt.count || !strings.Contains(fixed, "as Person;") || !strings.Contains(fixed, "$other->name") {
				t.Fatal(fixed)
			}
		}
		for _, tt := range [][2]string{{"strlen", "other"}, {"$p->gr", "taken"}, {"$p->gr", "invalid-name"}, {"$ms", "p"}, {"class Us", "class"}, {"as Per", "Another"}} {
			if edit, err := rename(tt[0], tt[1]); err == nil || edit != nil {
				t.Errorf("unsafe rename %+v: %+v", tt, edit)
			}
		}
	})
}

func TestParameterRename(t *testing.T) {
	src := `<?php
class Item {
    public function __construct(public string $label) { echo $label; }
    public static string $text;
    public function test(string $text) {
        echo self::$text;
        $f = function() use ($text) { return $text; };
        $g = fn() => $text;
        return $text;
    }
}
function check() {
    $item = new Item(label: 'A');
    echo $item->label;
    $item->test(text: 'x');
    other(text: 'keep');
}
`
	withPHP(t, src, func(v document.View, idx *index.Index, pos func(string) lsp.Position) {
		for _, tt := range []struct {
			before string
			count  int
		}{{"string $lab", 4}, {"echo $lab", 4}, {"->lab", 4}, {"test(string $te", 6}, {"use ($te", 6}, {"fn() => $te", 6}} {
			edit, err := Rename(context.Background(), v, idx, pos(tt.before), "updated", "", nil)
			if err != nil {
				t.Error(err)
				continue
			}
			fixed := applyEdits(t, v, edit.Changes[v.URI])
			if strings.Count(fixed, "updated") != tt.count || !strings.Contains(fixed, "self::$text") || !strings.Contains(fixed, "other(text: 'keep')") {
				t.Errorf("%s: %s", tt.before, fixed)
			}
		}
	})
}

func TestAliasAndReservedNames(t *testing.T) {
	src := `<?php
namespace Lib;
class User {}
namespace App;
use Lib\User as User;
function useIt(User $p) { return new User(); }
`
	withPHP(t, src, func(v document.View, idx *index.Index, pos func(string) lsp.Position) {
		edit, err := Rename(context.Background(), v, idx, pos("class Us"), "Member", "", nil)
		if err != nil {
			t.Fatal(err)
		}
		fixed := applyEdits(t, v, edit.Changes[v.URI])
		if strings.Count(fixed, "Member") != 2 || !strings.Contains(fixed, "as User;") {
			t.Fatal(fixed)
		}
		if _, err := Rename(context.Background(), v, idx, pos("class Us"), "int", "", nil); err == nil {
			t.Error("reserved class name accepted")
		}
	})
}

func TestImportSafety(t *testing.T) {
	for _, src := range []string{
		"<?php use A\\B; function example( {",
		"<?php use A\\{B, /* keep */ C}; new B();",
		"<?php use function A\\a, A\\b; a(); b();",
		"<?php use const A\\A, A\\B; echo A, B;",
		"<?php use A\\B; try {} catch (B $e) {}",
		"<?php use A\\B; $ok = $x instanceof B;",
		"<?php use A\\B; new B\\Nested();",
		"<?php use A\\B; #[B] class Example {}",
		"<?php use A\\B; class Example {use B;}",
		"<?php use A\\B; /** @var B $b */ $b=load();",
	} {
		withPHP(t, src, func(v document.View, idx *index.Index, pos func(string) lsp.Position) {
			if d := ImportDiagnostics(v); len(d) != 0 {
				t.Errorf("unsafe cleanup of %s: %+v", src, d)
			}
		})
	}
}

func TestRenameFunctionAndConstants(t *testing.T) {
	src := `<?php
namespace Lib;
function helper() {}
const EXACT = 1;
namespace App;
use function Lib\helper;
use const Lib\EXACT;
helper();
echo EXACT;
`
	withPHP(t, src, func(v document.View, idx *index.Index, pos func(string) lsp.Position) {
		for _, before := range []string{"function hel", "const EXA"} {
			edit, err := Rename(context.Background(), v, idx, pos(before), "Replaced", "", nil)
			if err != nil {
				t.Error(err)
				continue
			}
			if fixed := applyEdits(t, v, edit.Changes[v.URI]); strings.Count(fixed, "Replaced") != 3 {
				t.Error(fixed)
			}
		}
	})
}

func TestRenameImportAndPromotionConflicts(t *testing.T) {
	src := `<?php
namespace Lib;
class User { public function __construct(public string $name, string $other) {} }
namespace App;
use Lib\User;
use Different\Member;
`
	withPHP(t, src, func(v document.View, idx *index.Index, pos func(string) lsp.Position) {
		for _, tt := range [][2]string{{"class Us", "Member"}, {"string $na", "other"}} {
			if edit, err := Rename(context.Background(), v, idx, pos(tt[0]), tt[1], "", nil); err == nil {
				t.Errorf("conflicting rename %+v", edit)
			}
		}
	})
}

func TestRenameDistinctImportSpaces(t *testing.T) {
	src := `<?php
namespace Lib;
class Sample {}
const Sample = 1;
namespace App;
use Lib\Sample;
use const Lib\Sample;
new Sample();
echo Sample, \Lib\Sample;
`
	withPHP(t, src, func(v document.View, idx *index.Index, pos func(string) lsp.Position) {
		edit, err := Rename(context.Background(), v, idx, pos("const Sam"), "VALUE", "", nil)
		if err != nil {
			t.Fatal(err)
		}
		fixed := applyEdits(t, v, edit.Changes[v.URI])
		if strings.Count(fixed, "VALUE") != 4 || !strings.Contains(fixed, "new Sample();") || !strings.Contains(fixed, "echo VALUE, \\Lib\\VALUE;") {
			t.Fatal(fixed)
		}
	})
}

func TestKeepSharedImportKeyword(t *testing.T) {
	src := `<?php
use function A\a, A\b;
use const A\A, A\B;
b();
echo B;
`
	withPHP(t, src, func(v document.View, idx *index.Index, pos func(string) lsp.Position) {
		actions := actionsAt(v, idx, pos("use function"), "source.organizeImports")
		if len(actions) != 1 {
			t.Fatalf("actions %+v", actions)
		}
		fixed := applyEdits(t, v, actions[0].Edit.Changes[v.URI])
		if !strings.Contains(fixed, "use function A\\b;\nuse const A\\B;") {
			t.Fatal(fixed)
		}
		sc := index.ParseFileScope(v.Root, v.Src, 0)
		if sc.FunctionImports["b"] != "A\\b" || sc.ConstImports["B"] != "A\\B" {
			t.Fatalf("incorrect imports %+v", sc)
		}
	})
}

func TestRenameLoopAndCatchVariables(t *testing.T) {
	src := `<?php
function run($items) {
    foreach ($items as $key => $value) {echo $key, $value;}
    try {} catch (Throwable $error) {echo $error;}
}
`
	withPHP(t, src, func(v document.View, idx *index.Index, pos func(string) lsp.Position) {
		for _, marker := range []string{"as $ke", "=> $val", "echo $err"} {
			edit, err := Rename(context.Background(), v, idx, pos(marker), "updated", "", nil)
			if err != nil || len(edit.Changes[v.URI]) != 2 {
				t.Errorf("%s: %+v %v", marker, edit, err)
			}
		}
	})
}

func TestRenameOtherAliasKind(t *testing.T) {
	src := `<?php
namespace Lib;
class Sample {}
const Sample = 1;
namespace App;
use const Lib\Sample as Sample;
use Lib\Sample;
new Sample();
echo Sample;
`
	withPHP(t, src, func(v document.View, idx *index.Index, pos func(string) lsp.Position) {
		edit, err := Rename(context.Background(), v, idx, pos("class Sam"), "Item", "", nil)
		if err != nil {
			t.Fatal(err)
		}
		fixed := applyEdits(t, v, edit.Changes[v.URI])
		if strings.Count(fixed, "Item") != 3 || !strings.Contains(fixed, "new Item();") || !strings.Contains(fixed, "echo Sample;") {
			t.Fatal(fixed)
		}
	})
}
