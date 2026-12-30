package analysis

import (
	"context"
	"strings"
	"testing"

	"github.com/weeisc/phplsp/internal/config"
	"github.com/weeisc/phplsp/internal/document"
	"github.com/weeisc/phplsp/internal/index"
	"github.com/weeisc/phplsp/internal/lsp"
)

func TestPhase13FixAll(t *testing.T) {
	src := `<?php
use Lib\Unused;
function f(string $s=null, Foo|Bar $x=null, ?int $i=null, mixed $m=null){
 echo "${s}", "${$s}", "${s[0]}";
}
function sideEffects(){ $tmp=work(); }
`
	withPHP(t, src, func(v document.View, idx *index.Index, pos func(string) lsp.Position) {
		p := lsp.CodeActionParams{}
		p.Context.Only = []string{"source.fixAll.phplsp"}
		act := CodeActions(context.Background(), v, nil, p, config.PHP84)
		if len(act) != 1 {
			t.Fatalf("fixes %+v", act)
		}
		got := applyEdits(t, v, act[0].Edit.Changes[v.URI])
		want := strings.ReplaceAll(strings.ReplaceAll(strings.ReplaceAll(strings.ReplaceAll(src, "use Lib\\Unused;\n", ""), "string $s", "?string $s"), "Foo|Bar $x", "Foo|Bar|null $x"), "${s}", "{$s}")
		if got != want {
			t.Errorf("%s want %s", got, want)
		}
		withPHP(t, got, func(after document.View, _ *index.Index, _ func(string) lsp.Position) {
			if after.Root.HasError() || len(CodeActions(context.Background(), after, nil, p, config.PHP84)) > 0 {
				t.Error("not idempotent")
			}
		})
		p.Context.Only = []string{"quickfix"}
		p.Range.Start = pos("$tmp")
		p.Range.End = p.Range.Start
		acts := CodeActions(context.Background(), v, idx, p, config.PHP84)
		if len(acts) != 1 || !strings.Contains(applyEdits(t, v, acts[0].Edit.Changes[v.URI]), " work();") {
			t.Errorf("must preserve call %+v", acts)
		}
	})
}

func TestPhase13LateStaticFactory(t *testing.T) {
	checkFlow(t, `<?php
 class BaseService{
  private static $cache=[];
  public static function me(): BaseService {
   $class=get_called_class();
   if(!isset(self::$cache[$class])){self::$cache[$class]=new $class();}
   return self::$cache[$class];
  }
  public static function base():BaseService { return new self(); }
 }
 class Task extends BaseService {public function run(){}}
 Task::me()->run();
 Task::me()->missing();
 Task::base()->run();`, "php-undefined-method:missing", "php-undefined-method:run")
}

func TestPhase13FixBoundary(t *testing.T) {
	withPHP(t, `<?php
function f($a=1,$b){$used=work();echo $used;}
function g(){ $local=/* keep */work(); }
function h(string $a=null,$required){}
`, func(v document.View, idx *index.Index, pos func(string) lsp.Position) {
		if got := actionsAt(v, idx, pos("$a"), "source.fixAll"); len(got) != 0 {
			t.Error(got)
		}
		for _, word := range []string{"$used", "$local"} {
			if got := actionsAt(v, idx, pos(word), "quickfix"); len(got) != 0 {
				t.Error(got)
			}
		}
	})
}

func TestPhase13FluentAndPrivate(t *testing.T) {
	withPHP(t, `<?php
 namespace Lib{ class ThisType{} }
 namespace App{
 use Lib\ThisType as This;
 class Job {
 /** @return This */
 function configure(){ $this->prepared=true;return $this;}
 private function log(){ echo $this->taskId,$this->typo; }
 function handle(){ $this->taskId=1; $this->log(); }
 }
 (new Job())->configure()->handle();
 }`, func(v document.View, _ *index.Index, _ func(string) lsp.Position) {
		cfg := config.Default()
		cfg.PHPVersion = config.PHP81
		idx := index.New(cfg, v.Encoding)
		idx.UpdateDocument(v)
		ds := FlowDiagnostics(v, idx)
		if len(ds) != 1 || !strings.Contains(ds[0].Message, "typo") {
			t.Errorf("unexpected diagnostics %+v", ds)
		}
	})
}
