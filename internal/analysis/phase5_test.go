package analysis

import (
	"strings"
	"testing"

	"github.com/weeisc/phplsp/internal/config"
	"github.com/weeisc/phplsp/internal/document"
	"github.com/weeisc/phplsp/internal/index"
	"github.com/weeisc/phplsp/internal/lsp"
)

const models = `<?php
namespace Domain;
trait Factory {
    public static function factory(): self { return new self(); }
}
class User {
    use Factory;
    public string $name;
    public static function guest(): self { return new self(); }
    public static function create(): static { return new static(); }
    public function greet(string $prefix): string { return $prefix; }
}
class Admin extends User {
    public function manage() {}
    public function base(): parent { return $this; }
}
namespace Data;
use Domain\User as Entity;
class Repo {
    public ?Entity $current;
    public static Entity $primary;
    /** @var Entity|null */
    public $cached;
    public function find(): ?Entity { return $this->current; }
    /** @return Entity */
    public function fetch() {}
    /** @return Entity */
    public function typed(): string { return ''; }
    /** @return Entity | Repo */
    public function ambiguous() {}
    public function query(): static { return $this; }
}
function make(): Entity { return Entity::guest(); }
namespace App;
use Domain\User;
use Domain\Admin;
use Data\Repo;
use function Data\make as person;
`

func TestInferredMemberFeatures(t *testing.T) {
	src := models + `
class Controller {
    public function __construct(private Repo $repo) {}
    /** @param User $param */
    public function run($param) {
        $guest = User::guest();
        $guest->greet('x');
        $this->repo->query()->find()?->greet('x');
        $this->repo->current?->greet('x');
        $this->repo->cached->greet('x');
        $this->repo->fetch()->greet('x');
        $param->greet('x');
        /** @var User $local */
        $local = unknown();
        $local->greet('x');
        $other = \Data\make();
        $alias = $other;
        $alias->greet('x');
        (new Repo())->find()->greet('x');
    }
}
`
	withPHP(t, src, func(v document.View, idx *index.Index, pos func(string) lsp.Position) {
		prefixes := []string{"$guest->", "$this->repo->query()->find()?->", "$this->repo->current?->", "$this->repo->cached->", "$this->repo->fetch()->", "$param->", "$local->", "$alias->", "(new Repo())->find()->"}
		for _, prefix := range prefixes {
			t.Run(prefix, func(t *testing.T) {
				if !hasCompletion(Completion(v, idx, config.PHP83, pos(prefix+"gr")), "greet") {
					t.Error("missing completion")
				}
				point := pos(prefix + "gre")
				defs := Definition(v, idx, point)
				if len(defs) != 1 || defs[0].Range.Start != pos("public function ") {
					t.Errorf("definition: %+v", defs)
				}
				if h := Hover(v, idx, point); h == nil || !strings.Contains(h.Contents.Value, "greet(string") {
					t.Error("missing hover")
				}
				if sig := SignatureHelp(v, idx, pos(prefix+"greet(")); sig == nil || !strings.Contains(sig.Signatures[0].Label, "greet(string") {
					t.Error("missing signature")
				}
			})
		}
		refs := References(v, idx, pos("function gre"), false, nil)
		if len(refs) != len(prefixes) {
			t.Errorf("got %d greet references", len(refs))
		}
		hints := InlayHints(v, idx, lsp.Range{End: pos("$alias->greet('x');")})
		var params int
		for _, h := range hints {
			if h.Kind == lsp.InlayHintParameter {
				params++
			}
		}
		if params != len(prefixes)-1 {
			t.Errorf("got %d parameter hints", params)
		}
	})
}

func TestCompletionAtEndOfBuffer(t *testing.T) {
	for _, expr := range []string{
		"$guest = User::guest(); $guest->",
		"function test(Repo $repo) { $repo->find()->",
		"function test(Repo $repo) { $repo->find()->gre",
	} {
		withPHP(t, models+expr, func(v document.View, idx *index.Index, pos func(string) lsp.Position) {
			if !hasCompletion(Completion(v, idx, config.PHP83, pos(expr)), "greet") {
				t.Errorf("missing completion at end of %s", expr)
			}
		})
	}
}

func TestIncompleteAndAmbiguousTypes(t *testing.T) {
	for _, tt := range []struct{ expr, want, absent string }{
		{"User::guest()->", "name", "manage"},
		{"Admin::factory()->", "name", "manage"},
		{"person()->", "greet", ""},
		{"Admin::create()->base()->", "greet", "manage"},
		{"Repo::$primary->", "greet", "find"},
		{"Admin::create()->", "manage", ""},
		{"Admin::guest()->", "greet", "manage"},
		{"$repo->query()->find()?->", "greet", "find"},
		{"$u = new User(); $u = unknown(); $u->", "", "greet"},
		{"$u = new User(); $u = $u; $u->", "greet", ""},
		{"$u = new User(); $fn = function(){ $u = new Repo(); }; $u->", "greet", "find"},
		{"$repo->unknown()->", "", "find"},
		{"$conflict->", "", "greet"},
		{"/** @var User $u */ $u->", "greet", ""},
		{"/** @var User[] $u */ $u->", "", "greet"},
		{"$u = $u; $u->", "", "greet"},
		{"$maybe?->", "greet", ""},
		{"$repo->typed()->", "", "greet"},
		{"$repo->ambiguous()->", "", "greet"},
		{"/** @var User */ $u = unknown(); $u->", "greet", ""},
		{"$repo->find()\n            ->", "greet", ""},
		{"$r = new Repo(); $r->current->", "greet", ""},
		{"$u = Admin::create(); $u->", "manage", ""},
		{"$repo = User::guest(); $repo->", "greet", "find"},
	} {
		t.Run(tt.expr, func(t *testing.T) {
			withPHP(t, models+"function test(Repo $repo, User|Repo $conflict, User|null $maybe) { "+tt.expr+"\n}", func(v document.View, idx *index.Index, pos func(string) lsp.Position) {
				list := Completion(v, idx, config.PHP83, pos(tt.expr))
				if tt.want != "" && !hasCompletion(list, tt.want) || tt.absent != "" && hasCompletion(list, tt.absent) {
					t.Errorf("want %q without %q, got %+v", tt.want, tt.absent, list.Items)
				}
			})
		})
	}
}
