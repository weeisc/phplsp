package analysis

import (
	"strings"
	"testing"

	"github.com/weeisc/phplsp/internal/config"
	"github.com/weeisc/phplsp/internal/document"
	"github.com/weeisc/phplsp/internal/index"
	"github.com/weeisc/phplsp/internal/lsp"
)

func withPHP(t *testing.T, src string, check func(document.View, *index.Index, func(string) lsp.Position)) {
	t.Helper()
	mgr, err := document.NewManager(document.EncodingUTF16)
	if err != nil {
		t.Fatal(err)
	}
	defer mgr.CloseAll()
	idx := index.New(config.Default(), document.EncodingUTF16)
	const uri = "file:///Example.php"
	mgr.Open(uri, 1, src)
	mgr.WithDocument(uri, func(v document.View) {
		idx.UpdateDocument(v)
		check(v, idx, func(before string) lsp.Position {
			off := strings.Index(src, before)
			if off < 0 {
				t.Fatalf("missing marker %q", before)
			}
			return v.Lines.PositionFromOffset(off+len(before), v.Encoding)
		})
	})
}

func TestMemberVisibility(t *testing.T) {
	withPHP(t, `<?php
trait Secrets { private function token() {} }
class BaseType {
    use Secrets;
    private const KEY = 1;
    protected static function boot() {}
    public function __construct(private string $secret) {}
    protected string $value;
    public function read() { $this->token(); }
}
class ChildType extends BaseType {
    public function run() { $this->read(); self::boot(); }
}
function outside(ChildType $obj) { $obj->read(); ChildType::class; }
`, func(v document.View, idx *index.Index, pos func(string) lsp.Position) {
		for _, tt := range []struct{ prefix, want, hidden string }{
			{"$obj->", "read", "secret value token"},
			{"ChildType::", "class", "KEY boot"},
			{"run() { $this->", "read value", "secret token"},
			{"self::", "boot", "KEY"},
			{"read() { $this->", "secret value token", ""},
		} {
			items := Completion(v, idx, config.PHP83, pos(tt.prefix))
			for _, name := range strings.Fields(tt.want) {
				if !hasCompletion(items, name) {
					t.Errorf("%s missing %s", tt.prefix, name)
				}
			}
			for _, name := range strings.Fields(tt.hidden) {
				if hasCompletion(items, name) {
					t.Errorf("%s exposed %s", tt.prefix, name)
				}
			}
		}
	})
}

func TestAliasReferences(t *testing.T) {
	withPHP(t, `<?php
namespace Domain;
class User {}
namespace App;
use Domain\User as Person;
function visit(Person $p) {}
visit(new Person());
`, func(v document.View, idx *index.Index, pos func(string) lsp.Position) {
		refs := References(v, idx, pos("class Us"), false, nil)
		for _, prefix := range []string{"use Domain\\", "function visit(", "visit(new "} {
			found := false
			for _, loc := range refs {
				if loc.Range.Start == pos(prefix) {
					found = true
				}
			}
			if !found {
				t.Errorf("missing reference after %s: %+v", prefix, refs)
			}
		}
	})
}

func TestReferencesFromDeclarations(t *testing.T) {
	withPHP(t, `<?php
class User {
    public string $name;
    function greet() { return $this->name; }
}
class Other { function greet() {} }
function run(User $user) {
    $user->greet();
    $fn = function ($user) { return $user; };
}
run(new User());
`, func(v document.View, idx *index.Index, pos func(string) lsp.Position) {
		for _, marker := range []string{"function gre", "$user->gre", "string $na", "function ru", "User $us"} {
			for _, include := range []bool{false, true} {
				want := 1
				if include {
					want++
				}
				locs := References(v, idx, pos(marker), include, nil)
				if len(locs) != want {
					t.Errorf("%s include=%t: got %+v", marker, include, locs)
				}
			}
		}
	})
}
