package analysis

import (
	"strings"
	"testing"

	"github.com/weeisc/phplsp/internal/config"
	"github.com/weeisc/phplsp/internal/document"
	"github.com/weeisc/phplsp/internal/index"
	"github.com/weeisc/phplsp/internal/lsp"
)

func TestBusinessTypes(t *testing.T) {
	withPHP(t, `<?php
namespace Domain;
class Base {
 /** @return static */
 public static function me(): Base {}
 /** @return static */
 public static function other(): Service {}
 public function __construct(){}
 protected function boot(){}
}
class Service {function send(){}}
class Task extends Base {
 private $client;
 private $ambiguous;
 public function __construct(){
  parent::__construct();
  $this->client=new Service();
  $this->ambiguous=new Service();
  $this->ambiguous=null;
 }
 public function execute(){
  parent::boot();
  $this->client->send();
  $this->ambiguous->send();
 }
 public static function run(){parent::boot();}
}
$obj=Task::me();
$obj->execute();
Task::other()->send();
Task::me() // comment
 ->execute();
`, func(v document.View, idx *index.Index, pos func(string) lsp.Position) {
		for _, tc := range [][2]string{{"$obj->", "execute"}, {"$this->client->", "send"}, {"parent::", "__construct"}, {"parent::bo", "boot"}, {"// comment\n ->", "execute"}, {"Task::other()->", "send"}} {
			p := pos(tc[0])
			if !hasCompletion(Completion(v, idx, config.PHP81, p), tc[1]) || len(Definition(v, idx, p)) != 1 {
				t.Error(tc)
			}
		}
		if hasCompletion(Completion(v, idx, config.PHP81, pos("run(){parent::")), "boot") || hasCompletion(Completion(v, idx, config.PHP81, pos("$this->ambiguous->")), "send") {
			t.Error("invalid receiver")
		}
	})
}

func TestCatchAndMagicMethods(t *testing.T) {
	withPHP(t, `<?php
namespace Domain;
use RuntimeException as Failure;
class Local extends Failure {public function explain(){}}
try{}catch(Local $e){ $e->explain(); $e->getMessage(); }
try{}catch(Failure|\Error $err){$err->getLine();}
try{}catch(Failure $oops){$oops->getFile();}
$e->explain();
/**
 * @method    $this  addMinutes(int $n = 1)    Increment.
 * @method static Clock make()
 */
class Clock {public function format(){}}
Clock::make()->addMinutes(2)->format();
`, func(v document.View, idx *index.Index, pos func(string) lsp.Position) {
		for _, tc := range [][2]string{{"$e->", "explain"}, {"$e->getM", "getMessage"}, {"$err->", "getLine"}, {"$oops->", "getFile"}, {"Clock::make()->", "addMinutes"}, {"->addMinutes(2)->", "format"}} {
			p := pos(tc[0])
			if !hasCompletion(Completion(v, idx, config.PHP81, p), tc[1]) || Hover(v, idx, p) == nil {
				t.Error(tc)
			}
		}
		if len(Definition(v, idx, pos("$err->getL"))) != 0 || Hover(v, idx, pos("}\n$e->exp")) != nil || hasCompletion(Completion(v, idx, config.PHP81, pos("Clock::")), "addMinutes") {
			t.Error("unexpected symbol")
		}
		sig := SignatureHelp(v, idx, pos("Clock::make()->addMinutes("))
		if sig == nil || !strings.Contains(sig.Signatures[0].Label, "addMinutes") {
			t.Error("magic signature")
		}
	})
}

// A literal macro in a provider should be available on subclasses as well.
func TestBusinessMacrosAndHelpers(t *testing.T) {
	withPHP(t, `<?php
namespace Illuminate\Http;
class Request {public function all(){}}
namespace Illuminate\Support;
class Carbon {public function format(){}}
namespace Illuminate\Contracts\Routing;
interface ResponseFactory {public function json();}
namespace App;
use Illuminate\Http\Request;
class Input extends Request {}
class Provider extends \Illuminate\Support\ServiceProvider {
 public function boot(){
  Request::macro('logId',function(int $value): Input {});
  Request::macro('all',function(){});
  if ($flag) {Request::macro('conditional',function(){});}
 }
}
class Other {public function boot(){Request::macro('invalid',function(){});}}
function work(Input $input){
 $input->logId(1)->all();
 request()->logId(1);
 request('key')->all();
 response()->json();
 now()->format();
}
namespace Other;
function request(){}
request()->all();
`, func(v document.View, idx *index.Index, pos func(string) lsp.Position) {
		for _, tc := range [][3]string{{"$input->", "logId", "macro('logId"}, {"request()->", "logId", "macro('logId"}, {"->logId(1)->", "all", "function all"}, {"response()->", "json", "function json"}, {"now()->", "format", "function format"}} {
			p := pos(tc[0])
			d := Definition(v, idx, p)
			if !hasCompletion(Completion(v, idx, config.PHP81, p), tc[1]) || len(d) != 1 || d[0].Range.Start.Line != pos(tc[2]).Line {
				t.Error(tc)
			}
		}
		list := Completion(v, idx, config.PHP81, pos("$input->"))
		if hasCompletion(list, "invalid") || hasCompletion(list, "conditional") || Hover(v, idx, pos("request('key')->al")) != nil || Hover(v, idx, pos("request(){}\nrequest()->al")) != nil {
			t.Error("unrelated macro or helper")
		}
		idx.RemoveFile(v.URI)
		if idx.FindMethod("Illuminate\\Http\\Request", "logId") != nil {
			t.Error("stale macro")
		}
	})
}

func TestBusinessClassStringsAndBuilder(t *testing.T) {
	withPHP(t, `<?php
namespace App;
use Illuminate\Database\Eloquent\Builder;
class Row extends \Illuminate\Database\Eloquent\Model {
 public static function query($part=0): Builder {}
 public function change(){}
}
class Task {
 protected static $model=Row::class;
 private static $unknown='Row';
 public function run(Builder $builder){
  self::$model::query(1)->first()->change();
  self::$model->change();
  self::$unknown::query();
  $builder->where('x',1)->get()->toArray();
  $builder->get()->first()->change();
 }
}
date_create('2025-01-01')->format('Y');
`, func(v document.View, idx *index.Index, pos func(string) lsp.Position) {
		for _, tc := range [][2]string{{"self::$model::", "query"}, {"->first()->", "change"}, {"->get()->", "toArray"}, {"date_create('2025-01-01')->", "format"}} {
			if !hasCompletion(Completion(v, idx, config.PHP81, pos(tc[0])), tc[1]) {
				t.Error(tc)
			}
		}
		for _, m := range []string{"self::$model::que", "->first()->ch", "->format"} {
			if Hover(v, idx, pos(m)) == nil {
				t.Error(m)
			}
		}
		for _, m := range []string{"self::$model->ch", "self::$unknown::que", "$builder->get()->first()->ch"} {
			if Hover(v, idx, pos(m)) != nil {
				t.Error(m)
			}
		}
		if SignatureHelp(v, idx, pos("self::$model::query(")) == nil {
			t.Error("static property signature")
		}
	})
}
