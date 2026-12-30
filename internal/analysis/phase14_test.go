package analysis

import (
	"strings"
	"testing"

	"github.com/weeisc/phplsp/internal/config"
	"github.com/weeisc/phplsp/internal/document"
	"github.com/weeisc/phplsp/internal/index"
	"github.com/weeisc/phplsp/internal/lsp"
)

const genericSample = `<?php
namespace Domain;
use Illuminate\Support\Collection;
class Base {}
class User extends Base { public function greet() {} }
class Other {}
/** @template Item of Base */
class Box {
 /** @var Item */
 public $item;
 /** @param Item $value */
 function __construct($value) {}
 /** @return Item */
 function get(): Base {}
}
/** @extends Box<User> */
class UserBox extends Box {}
/**
 * @template T of Base
 * @param class-string<T> $class
 * @return T
 */
function make(string $class): Base {}
/**
 * @template T
 * @param array<int|string, T> $map
 * @return T|null
 */
function lookup(array $map, ?string $code): mixed {}
/**
 * @template T
 * @param T $a
 * @param T $b
 * @return T
 */
function same($a,$b) {}
/** @return Collection<int, User> */
function users(): Collection {}
namespace App;
use Domain\User as Person;
use Domain\Box;
use Domain\UserBox;
use Domain\Other;
use Illuminate\Support\Collection;
use function Domain\{make,lookup,same,users};
/**
 * @param Collection<int, Person> $rows
 * @param Box<Person> $box
 */
function example(Collection $rows, Box $box) {
 $user = make(class: Person::class);
 $user->greet();
 $box->get()->greet();
 $box->item->greet();
 (new Box(new Person))->get()->greet();
 (new UserBox)->get()->greet();
 $rows->first()->greet();
 foreach ($rows as $row) { $row->greet(); }
 $rows->each(fn($entry) => $entry->greet());
 /** @var Collection<int, Person> $local */
 $local = unknown();
 $local->filter()->first()->greet();
 users()[0]->greet();
 /** @var array<string, Person> $map */
 $map = unknown();
 lookup($map, 'id')?->greet();
 lookup(['k'=>new Person], 'k')?->greet();
 same(new Person,new Other)->greet();
 make(Other::class)->greet();
 make('unknown')->greet();
 $user = unknown();
 $user->greet();
}
`

func TestPhase14GenericCalls(t *testing.T) {
	withPHP(t, genericSample, func(v document.View, idx *index.Index, pos func(string) lsp.Position) {
		for _, marker := range []string{"$user->", "$box->get()->", "$box->item->", "(new Box(new Person))->get()->", "(new UserBox)->get()->", "$rows->first()->", "$row->", "$entry->", "$local->filter()->first()->", "users()[0]->", "lookup($map, 'id')?->", "lookup(['k'=>new Person], 'k')?->"} {
			p := pos(marker + "gr")
			d := Definition(v, idx, p)
			if len(d) != 1 || d[0].Range.Start.Line != pos("function greet").Line || !hasCompletion(Completion(v, idx, config.PHP81, p), "greet") || Hover(v, idx, p) == nil {
				t.Errorf("missing User::greet at %s", marker)
			}
		}
		for _, marker := range []string{"same(new Person,new Other)->gr", "make(Other::class)->gr", "make('unknown')->gr", "$user = unknown();\n $user->gr"} {
			if hasCompletion(Completion(v, idx, config.PHP81, pos(marker)), "greet") {
				t.Errorf("unexpected User at %s", marker)
			}
		}
	})
}

func TestPhase14VariableFeedback(t *testing.T) {
	withPHP(t, genericSample, func(v document.View, idx *index.Index, pos func(string) lsp.Position) {
		for _, marker := range []string{"$us", "$user = make(class: Person::class);\n $us", "as $ro"} {
			h := Hover(v, idx, pos(marker))
			if h == nil || !strings.Contains(h.Contents.Value, `Domain\User`) {
				t.Errorf("hover %s: %+v", marker, h)
			}
		}
		hints := InlayHints(v, idx, lsp.Range{Start: pos("function example("), End: pos(" $user->greet();")})
		found := false
		for _, h := range hints {
			if h.Kind == lsp.InlayHintType && h.Position == pos("$user") && h.Label == ": User" {
				found = true
			}
		}
		if !found {
			t.Errorf("type hint: %+v", hints)
		}
	})
}

func TestPhase14NestedAndNullable(t *testing.T) {
	src := genericSample + `
/**
 * @template V
 * @property-read V $current
 * @method V read()
 */
class RecordSet {}
/** @template T */
interface Loader {
 /** @return T */
 public function load();
}
/** @implements Loader<Person> */
abstract class People implements Loader {}
/**
 * @template T of Person
 * @param T $p
 * @return T
 */
function bounded($p) { $p->greet(); return $p; }
/**
 * @template T
 * @param T $value
 * @return T
 */
function wrong($value): int { return 1; }
/**
 * @param RecordSet<Person> $set
 * @param Collection<int, Box<Person>> $boxes
 */
function check($set, Collection $boxes, People $people) {
 $people->load()->greet();
 wrong(new Person)->greet();
 lookup([new Person,new Other], 'key')->greet();
 $set->current->greet();
 $set->read()->greet();
 $boxes->first()->get()->greet();
 $map = [new Person];
 $maybe = lookup($map,"key");
 $maybe?->greet();
 collect([new Person])->first()->greet();
 $x = 10;
 echo $x;
 $x = unknown();
 echo $x;
}
`
	withPHP(t, src, func(v document.View, idx *index.Index, pos func(string) lsp.Position) {
		for _, m := range []string{"$people->load()->", "$p->", "$set->current->", "$set->read()->", "$boxes->first()->get()->", "$maybe?->", "collect([new Person])->first()->"} {
			if d := Definition(v, idx, pos(m+"gr")); len(d) != 1 || d[0].Range.Start.Line != pos("function greet").Line {
				t.Errorf("missing %s", m)
			}
		}
		for _, marker := range []string{"wrong(new Person)->gr", "lookup([new Person,new Other], 'key')->gr"} {
			if len(Definition(v, idx, pos(marker))) != 0 {
				t.Errorf("unexpected type %s", marker)
			}
		}
		if h := Hover(v, idx, pos("$maybe = look")); h == nil || !strings.Contains(h.Contents.Value, "Domain\\User|null") {
			t.Errorf("generic call hover %+v", h)
		}
		if h := Hover(v, idx, pos("$may")); h == nil || !strings.Contains(h.Contents.Value, "User|null") {
			t.Errorf("nullable hover %+v", h)
		}
		if h := Hover(v, idx, pos("echo $x")); h == nil || !strings.Contains(h.Contents.Value, "int $x") {
			t.Errorf("scalar hover %+v", h)
		}
		if h := Hover(v, idx, pos("$x = unknown();\n echo $x")); h != nil {
			t.Errorf("stale scalar %+v", h)
		}
		if d := Definition(v, idx, pos("@template T of Ba")); len(d) != 1 || d[0].Range.Start.Line != pos("class Base").Line {
			t.Errorf("bound definition %+v", d)
		}
		if h := InlayHints(v, idx, lsp.Range{Start: pos("$maybe = lookup($map,"), End: pos("$maybe = lookup($map,\"key")}); len(h) != 1 || h[0].Kind != lsp.InlayHintParameter {
			t.Errorf("range %+v", h)
		}
	})
}
