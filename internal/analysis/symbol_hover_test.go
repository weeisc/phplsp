package analysis

import (
	"strings"
	"testing"

	"github.com/weeisc/phplsp/internal/document"
	"github.com/weeisc/phplsp/internal/index"
	"github.com/weeisc/phplsp/internal/lsp"
)

func TestSymbolHoverCards(t *testing.T) {
	withPHP(t, `<?php
namespace Shop;
interface Contract {}
trait Logging {}
abstract class Base {}
/** An order.
 * @property-read string $number Order number
 */
final class Order extends Base implements Contract {
 use Logging;
 /** @var array<string, int> Quantities */
 protected static array $counts = [];
 final public const int LIMIT = 5, MORE = self::LIMIT + 1;
 /** @param string $name Display name */
 public function __construct(public readonly string $name = 'demo') {}
 public function run(){echo $this->number; echo $this->name; echo self::MORE;}
}
enum Status: string { case Ready = 'ready'; }
const REGION = 'CN';
/** Get an order.
 * @param int $id Order ID
 * @return Order
 */
function lookup(int $id = 2){
 $found = new Order();
 echo $id;
 return $found;
}
lookup(1);
strlen('a');
`, func(v document.View, idx *index.Index, pos func(string) lsp.Position) {
		for marker, want := range map[string][]string{
			"class Ord":      {"**Class**", "Shop", "final class Order extends Base implements Contract", "**Traits**", "Logging", "An order.", "**Properties**"},
			"interface Cont": {"**Interface**", "interface Contract"},
			"trait Log":      {"**Trait**", "trait Logging"},
			"class Bas":      {"abstract class Base"},
			"enum Stat":      {"**Enum**", "enum Status: string"},
			"case Rea":       {"case Ready = 'ready'", "Status"},
			"array $cou":     {"protected static array $counts = []", "array<string, int>", "Quantities"},
			"this->nam":      {"public readonly string $name", "Display name", "'demo'"},
			"this->num":      {"string $number", "Order number", "Virtual"},
			"int LIM":        {"final public const int LIMIT = 5"},
			"self::MOR":      {"public const int MORE = self::LIMIT + 1"},
			"const REG":      {"const REGION = 'CN'"},
			"}\nlook":        {"**Function**", "Shop", "function lookup(int $id = 2): Order", "Order ID"},
			"return $fou":    {"**Variable**", "Shop\\Order $found", "lookup", "Example.php#L25"},
			"echo $i":        {"**Parameter**", "int $id", "Order ID", "Example.php#L24"},
			"strle":          {"**Function**", "Built-in", "function strlen"},
		} {

			h := Hover(v, idx, pos(marker))
			if h == nil {
				t.Errorf("no hover at %s", marker)
				continue
			}
			for _, s := range want {
				if !strings.Contains(h.Contents.Value, s) {
					t.Errorf("%s missing %s: %s", marker, s, h.Contents.Value)
					break
				}
			}
		}
	})
}

func TestSymbolHoverGuards(t *testing.T) {
	withPHP(t, `<?php
if (! function_exists('respond')) {
 /** JSON response */
 function respond($data = []) { return $data; }
}
if (!function_exists('other')) { function wrong(){} }
if ($flag) { function conditional(){} }
if (!function_exists("strlen")) { function strlen($x){} }
respond([]);
`, func(v document.View, idx *index.Index, pos func(string) lsp.Position) {
		h := Hover(v, idx, pos("}\nrespo"))
		if h == nil || !strings.Contains(h.Contents.Value, "JSON response") || len(Definition(v, idx, pos("}\nrespo"))) != 1 {
			t.Errorf("guarded function %+v", h)
		}
		for _, name := range []string{"wrong", "conditional"} {
			if idx.FindFunction([]string{name}) != nil {
				t.Errorf("indexed %s", name)
			}
		}
		if f := idx.FindFunction([]string{"strlen"}); f == nil || !f.IsBuiltin {
			t.Error("overrode builtin")
		}
		h = Hover(v, idx, pos("return $dat"))
		if h == nil || !strings.Contains(h.Contents.Value, "**Parameter**") || !strings.Contains(h.Contents.Value, "[]") {
			t.Errorf("untyped parameter %+v", h)
		}
	})
}

func TestSymbolHoverProjectPatterns(t *testing.T) {
	withPHP(t, `<?php
namespace Example;
class Model extends \Framework\Model {
 /** @return int */
 public function attempts(){return 1;}
 public function run($data){
   $attempt = $this->attempts();
   $merged = ['code' => 200] + $data;
 }
}
class Job { public function handle(){} }
class Check extends \PHPUnit\Framework\TestCase {
 public function testJob($raw){
    $job = unserialize($raw);
    self::assertInstanceOf(Job::class,$job);
    $job->handle();
    $job = null;
    $job->handle();
 }
}
class Fake {
 public function test($obj){
   self::assertInstanceOf(Job::class, $obj);
   $obj->handle();
 }
}
`, func(v document.View, idx *index.Index, pos func(string) lsp.Position) {
		for marker, want := range map[string]string{"class Mod": "Model extends \\Framework\\Model", "$att": "int $attempt", "$mer": "array $merged", "$job->han": "function handle()"} {
			if h := Hover(v, idx, pos(marker)); h == nil || !strings.Contains(h.Contents.Value, want) {
				t.Errorf("%s: %+v", marker, h)
			}
		}
		for _, marker := range []string{"$job = null;\n    $job->han", "$obj->han"} {
			if h := Hover(v, idx, pos(marker)); h != nil {
				t.Errorf("incorrect assertion scope: %+v", h)
			}
		}
	})
}
