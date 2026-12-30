package analysis

import (
	"strings"
	"testing"

	"github.com/weeisc/phplsp/internal/config"
	"github.com/weeisc/phplsp/internal/document"
	"github.com/weeisc/phplsp/internal/index"
	"github.com/weeisc/phplsp/internal/lsp"
)

func TestCustomModelQuery(t *testing.T) {
	withPHP(t, `<?php
namespace Domain;
use Illuminate\Database\Eloquent\Builder;
trait QueryTrait {
    /** @return Builder */
    public static function query($suffix=null) {}
    /** @return Builder */
    public static function partition($part) {}
}
class CustomBuilder extends Builder {
    public function whereIn($column, $values) { return $this; }
    private function hidden() {}
}
class Model extends \Illuminate\Database\Eloquent\Model {
    use QueryTrait;
    /** @return CustomBuilder */
    public function newEloquentBuilder($query) {}
}
class Order extends Model {
    public function ship() {}
    public function scopeForPlatform($query, int $platform) {
        $query->where(function($nested) { $nested->whereNull('key'); });
        return $query;
    }
}
class Item extends Model {}
function test() {
    $q=Order::query(3);
    $instance=new Order();
    $instance->whereIn('key',[]);
    $item=$q->forPlatform(1)->whereIn('key',[])->select('key')->firstOrNew();
    $item->ship();
    Order::forPlatform(2)->first()->ship();
    Order::partition(2)->get()->keyBy('key')->first()->ship();
    Item::query()->whereIn('key',[]);
    $base=Order::query()->toBase();
    (clone $base)->selectRaw('1')->groupBy('key')->lockForUpdate()->get()->keyBy('key');
    $base->first()->ship();
}
`, func(v document.View, idx *index.Index, pos func(string) lsp.Position) {
		for _, tc := range [][2]string{{"$q->", "forPlatform whereIn select"}, {"$instance->", "forPlatform whereIn"}, {"$item->", "ship save"}, {"$nested->", "whereNull"}, {"->selectRaw('1')->", "groupBy"}, {"->get()->", "keyBy"}, {"Order::", "forPlatform"}} {
			list := Completion(v, idx, config.PHP83, pos(tc[0]))
			for _, want := range strings.Fields(tc[1]) {
				if !hasCompletion(list, want) {
					t.Errorf("%s missing %s", tc[0], want)
				}
			}
			if hasCompletion(list, "hidden") {
				t.Error("private builder method")
			}
		}
		for _, marker := range []string{"$item->sh", "Order::forPlatform(2)->first()->sh", "->keyBy('key')->first()->sh"} {
			if Hover(v, idx, pos(marker)) == nil {
				t.Error(marker)
			}
		}
		for _, tc := range [][2]string{{"$q->forP", "scopeForPlatform"}, {"->whereI", "function whereIn"}} {
			d := Definition(v, idx, pos(tc[0]))
			if len(d) != 1 || d[0].Range.Start.Line != pos(tc[1]).Line {
				t.Errorf("%s definition %+v", tc[0], d)
			}
		}
		sig := SignatureHelp(v, idx, pos("$q->forPlatform("))
		if sig == nil || len(sig.Signatures[0].Parameters) != 1 || strings.Contains(sig.Signatures[0].Label, "$query") {
			t.Errorf("scope signature %+v", sig)
		}
		if hasCompletion(Completion(v, idx, config.PHP83, pos("Item::query()->")), "forPlatform") || Hover(v, idx, pos("$base->first()->sh")) != nil {
			t.Error("model type leaked")
		}
	})
}

func TestFacadeCompletionSeparatesGlobalFunctions(t *testing.T) {
	withPHP(t, `<?php
class DB { public static function raw($value) {} }
DB::exp;
DB::raw(1);
exp(1);
`, func(v document.View, idx *index.Index, pos func(string) lsp.Position) {
		members := Completion(v, idx, config.PHP81, pos("DB::exp"))
		globals := Completion(v, idx, config.PHP81, pos("\nexp"))
		for _, name := range []string{"exp", "explode", "expm1"} {
			if hasCompletion(members, name) || !hasCompletion(globals, name) {
				t.Errorf("unexpected completion scope for %s", name)
			}
		}
		if !hasCompletion(Completion(v, idx, config.PHP81, pos("DB::ra")), "raw") {
			t.Error("missing DB::raw")
		}
	})
}

func TestLazyFacadeAndAuthProvider(t *testing.T) {
	withPHP(t, `<?php
namespace Domain;
interface Contract {}
class Api implements Contract { public static function fetch(int $id): Api {} public static function extra() {} }
abstract class BaseFacade extends \Illuminate\Support\Facades\Facade {}
/** @method static mixed fetch(int $id) */
class Storage extends BaseFacade {
 public static function getContract(): string {return Contract::class;}
 public static function getFacadeAccessor(): string {
    if(!static::$registered){
       static::$app->singleton(Contract::class,Api::class);
       static::$registered=true;
    }
    return static::getContract();
 }
}
class AuthProvider extends \Illuminate\Foundation\Support\Providers\AuthServiceProvider {
 public function boot(){
   $this->app->bind(Token::class,Api::class);
   $this->app->singleton(Client::class,function($app){$cfg=$app['config'];return new Api($cfg);});
   $this->app->singleton('dynamic',function($app){if ($app) return new Api(); return new Other();});
 }
}
Storage::fetch(1)->extra();
app(Token::class)->extra();
app(Client::class)->extra();
`, func(v document.View, idx *index.Index, pos func(string) lsp.Position) {
		for _, marker := range []string{"Storage::", "Storage::fetch(1)->", "app(Token::class)->", "app(Client::class)->"} {
			if !hasCompletion(Completion(v, idx, config.PHP83, pos(marker)), "extra") {
				t.Error(marker)
			}
		}
		if d := Definition(v, idx, pos("Storage::fet")); len(d) != 1 || d[0].Range.Start.Line != pos("class Api").Line {
			t.Errorf("facade implementation %+v", d)
		}
		if idx.BoundType("dynamic") != "dynamic" {
			t.Error("unsafe dynamic binding")
		}
	})
}

func TestQueryCallbacksAndTerminals(t *testing.T) {
	withPHP(t, `<?php
use Illuminate\Support\Facades\DB;
class Order extends \Illuminate\Database\Eloquent\Model {public function ship(){}}
function test(){
 $conn=DB::connection('example');
 $conn->transaction(function() use ($conn){
    $conn->update('example');
    $query=Order::query();
    $query->getModel()->ship();
    $query->getConnection()->transactionLevel();
    $query->get()->keyBy('key')->get(1)->ship();
    $plain=$query->toBase();
    $plain->joinSub($query,'t',function($join){ $join->on('a','=','b')->on('a','=','b'); });
    $plain->getConnection()->transactionLevel();
    $plain->get()->get(1)->ship();
    $query->pluck('key')->first()->ship();
 });
 $fn=function($conn){ $conn->commit(); };
}
`, func(v document.View, idx *index.Index, pos func(string) lsp.Position) {
		for _, tt := range [][2]string{{"DB::", "connection"}, {"$conn->", "transaction"}, {"$conn->up", "update"}, {"$query->getModel()->", "ship"}, {"$query->getConnection()->", "transactionLevel"}, {"$plain->getConnection()->", "transactionLevel"}, {"$join->", "on"}, {"$join->on('a','=','b')->", "on"}, {"->keyBy('key')->get(1)->", "ship"}} {
			if !hasCompletion(Completion(v, idx, config.PHP83, pos(tt[0])), tt[1]) {
				t.Error(tt)
			}
		}
		for _, tt := range [][2]string{{"$plain->get()->get(1)->", "ship"}, {"$query->pluck('key')->first()->", "ship"}, {"$conn->co", "commit"}} {
			if hasCompletion(Completion(v, idx, config.PHP83, pos(tt[0])), tt[1]) {
				t.Errorf("type leaked: %v", tt)
			}
		}
	})
}

func TestForwardedBuilderAndCollectionBatches(t *testing.T) {
	withPHP(t, `<?php
namespace Illuminate\Database\Query;
class Builder {
    public function useWritePdo() {}
    public function whereColumn($key, $value) {}
    public function whereIn($column,$values) {}
    protected function internalOnly() {}
}
namespace Example;
class Record extends \Illuminate\Database\Eloquent\Model { public function show() {} }
function run($updates) {
    $list=Record::query()->useWritePdo()->whereColumn('a','b')->get();
    $list->filter(fn($record) => $record->show())->first()->show();
    collect($updates)->chunk(10)->each(function($batch) { $batch->keys()->all(); });
    Record::whereColumn('a','b')->get();
    Record::query()->toBase()->whereIn('a',[]);
    collect($updates)->each(function($unknown){ $unknown->show(); });
}
`, func(v document.View, idx *index.Index, pos func(string) lsp.Position) {
		for _, marker := range []string{"->useWriteP", "->whereCol", "Record::whereCol", "$record->sh", "->first()->sh"} {
			if Hover(v, idx, pos(marker)) == nil {
				t.Error(marker)
			}
		}
		for _, pair := range [][2]string{{"collect($updates)->", "chunk"}, {"$batch->", "keys"}, {"$batch->keys()->", "all"}, {"->useWritePdo()->", "whereColumn"}} {
			if !hasCompletion(Completion(v, idx, config.PHP83, pos(pair[0])), pair[1]) {
				t.Error(pair)
			}
		}
		if Hover(v, idx, pos("$unknown->sh")) != nil || hasCompletion(Completion(v, idx, config.PHP83, pos("Record::query()->")), "internalOnly") {
			t.Error("inaccessible member or unknown collection element")
		}
	})
}
