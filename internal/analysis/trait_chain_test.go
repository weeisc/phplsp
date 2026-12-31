package analysis

import (
	"fmt"
	"testing"

	"github.com/weeisc/phplsp/internal/config"
	"github.com/weeisc/phplsp/internal/document"
	"github.com/weeisc/phplsp/internal/index"
	"github.com/weeisc/phplsp/internal/lsp"
)

func TestTraitAliasAndNarrowing(t *testing.T) {
	checkPhase18(t, `
trait Work {
 public function execute(): One {}
 protected function internal(): B {}
 function run(){
  if($this instanceof Worker && $this->enabled()){$this->special()->left();}
  return $this instanceof Worker ? $this->special()->left() : null;
 }
}
trait Wrapper {use Work;}
class Worker {
 use Wrapper {execute as private runOriginal;}
 public function enabled(){}
 public function special():One {}
 function process(){$this->runOriginal()->left();}
}
class Other {use Work;}
function outside(Worker $worker){$worker->runOriginal();}
`, map[string]string{"$this->ena": "enabled", "$this->spe": "special", "special()->le": "left", "? $this->spe": "special", "$this->runO": "runOriginal", "runOriginal()->le": "left"}, map[string]string{"$worker->runO": "runOriginal"})
}
func TestManyTraitHosts(t *testing.T) {
	src := `
trait Shared {function work(){$this->task()->left();$this->once();}}
class ParentJob {protected function task():One{}}
class Unique extends ParentJob {use Shared; public function once(){}}
`
	for i := 0; i < 42; i++ {
		src += fmt.Sprintf("class Child%d extends ParentJob {use Shared;}\n", i)
	}
	checkPhase18(t, src, map[string]string{"$this->ta": "task", "task()->le": "left"}, map[string]string{"$this->on": "once"})
}
func TestAnonymousParentScope(t *testing.T) {
	checkPhase18(t, `
 class Service {
  protected One $client;
  protected function start(): B{}
  private function secretBase(){}
 }
 class Wrapper {
  function outer(){}
  function run(){
   $s=new class() extends Service {
    public function go(){
     $this->client->left();
     $this->start()->right();
     parent::start()->right();
     $this->outer();
     $this->secretBase();
    }
   };
  }
 }
`, map[string]string{"$this->cli": "client", "client->le": "left", "$this->sta": "start", "start()->ri": "right", "parent::sta": "start"}, map[string]string{"$this->out": "outer", "$this->secr": "secretBase"})
}
func TestScopedChainReceivers(t *testing.T) {
	checkPhase18(t, `
 class Client {
  private static $instance;
  static function make($arg=null){if(is_null(self::$instance)){self::$instance=new self($arg);}return self::$instance;}
  public function fetch():One{}
 }
 class Wrong {
  private static $unrelated;
  static function make(){if(is_null(self::$unrelated)){self::$unrelated=new Client();}return self::$unrelated;}
  function unrelated(){}
 }
 class Consumer {function run(){Client::make()->fetch()->left(); Wrong::make()->unrelated();}}
 namespace Illuminate\Database\Query;
 class Builder {function getConnection(){} function whereRaw(){}}
 namespace Illuminate\Database\Eloquent;
 class Builder {}
 namespace Project;
 class Custom extends \Illuminate\Database\Eloquent\Builder {
  function run(){ $this->getConnection();$this->whereRaw('1')->custom(); }
  function custom(){}
 }
`, map[string]string{"Client::make()->fe": "fetch", "fetch()->le": "left", "$this->getC": "getConnection", "$this->whereR": "whereRaw", "whereRaw('1')->cu": "custom"}, map[string]string{"Wrong::make()->un": "unrelated"})
}

func TestRecursiveTraitBuilder(t *testing.T) {
	checkPhase18(t, `
 trait QueryHelpers {
 static function run($flags){
 $model=new One;
 if($flags)self::apply($model,$flags);
 $model->left();
 }
 private static function apply(&$builder,$flags){
 $builder->left();
 if($flags){self::apply($builder,[]);}
 }
 static function change(&$x,$flags){
 if($flags){self::change($x,[]);}else{$x=new B;}
 }
 }
 class QueryHost {use QueryHelpers;}
 function test($flags){
 $thing=new One;
 QueryHost::change($thing,$flags);
 $thing->left();
 }
`, map[string]string{"$builder->le": "left", "$model->le": "left"}, map[string]string{"$thing->le": "left"})
}

func TestApplicationHelperShadowing(t *testing.T) {
	for _, c := range []struct {
		dir  string
		want bool
	}{{"tests/Fixtures", true}, {"app", false}} {
		withPHP(t, `<?php
 namespace Illuminate\Http;
 class Request {function all(){}}
 namespace App;
 class Controller {function run(){request()->all();}}
`, func(v document.View, idx *index.Index, pos func(string) lsp.Position) {
			v.URI = "file:///demo/app/Controller.php"
			idx.UpdateDocument(v)
			withPHP(t, "<?php namespace App; function request() {}", func(helper document.View, _ *index.Index, _ func(string) lsp.Position) {
				helper.URI = "file:///demo/" + c.dir + "/helpers.php"
				idx.UpdateDocument(helper)
			})
			p := pos("request()->al")
			if hasCompletion(Completion(v, idx, config.PHP82, p), "all") != c.want || (len(Definition(v, idx, p)) > 0) != c.want {
				t.Errorf("wrong request() resolution with %s", c.dir)
			}
		})
	}
}
