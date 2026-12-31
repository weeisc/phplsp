package analysis

import (
	"strings"
	"testing"

	"github.com/weeisc/phplsp/internal/config"
	"github.com/weeisc/phplsp/internal/document"
	"github.com/weeisc/phplsp/internal/index"
	"github.com/weeisc/phplsp/internal/lsp"
)

func TestTraitMemberScope(t *testing.T) {
	const src = `<?php
class Transport {
 public function send() {}
 public function ready() {}
}
class BaseQueue {
 /** @var Transport */
 protected $transport;
 private function hidden() {}
 public function dispatch() {}
}
class SpecialQueue extends BaseQueue {}
trait Retry {
 private function validate(int $id) {}
 protected function prepare(): Transport {}
 function run() {
  $this->validate(1);
  $this->transport->send();
  $this->prepare()->ready();
  parent::dispatch();
  $this->hidden();
  $this->unique();
 }
}
class QueueA extends BaseQueue {use Retry; private function unique() {}}
class QueueB extends SpecialQueue {use Retry;}
function outside(QueueA|QueueB $queue) {
 $queue->validate(1);
 $queue->transport;
 $queue->prepare();
 $queue->dispatch();
}
`
	for _, tc := range []struct{ name, source string }{
		{"two hosts", src},
		{"one host", strings.Replace(src, "class QueueB extends SpecialQueue {use Retry;}", "class QueueB extends SpecialQueue {}", 1)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			withPHP(t, tc.source, func(v document.View, idx *index.Index, pos func(string) lsp.Position) {
				if v.Root.HasError() {
					t.Fatal("invalid fixture")
				}
				for _, test := range []struct {
					marker, member, declaration string
				}{
					{"$this->val", "validate", "private function validate"},
					{"$this->tran", "transport", "protected $transport"},
					{"transport->se", "send", "function send"},
					{"$this->pre", "prepare", "protected function prepare"},
					{"prepare()->re", "ready", "function ready"},
					{"parent::dis", "dispatch", "function dispatch"},
				} {
					p := pos(test.marker)
					items := Completion(v, idx, config.PHP82, p)
					defs := Definition(v, idx, p)
					hover := Hover(v, idx, p)
					if !hasCompletion(items, test.member) || len(defs) != 1 || defs[0].Range.Start.Line != pos(test.declaration).Line || hover == nil {
						t.Errorf("%s completion=%v definitions=%v hover=%v", test.marker, hasCompletion(items, test.member), defs, hover != nil)
					}
				}
				sig := SignatureHelp(v, idx, pos("$this->validate("))
				if sig == nil || len(sig.Signatures) != 1 || !strings.Contains(sig.Signatures[0].Label, "int $id") {
					t.Errorf("missing trait method signature: %+v", sig)
				}
				if hasCompletion(Completion(v, idx, config.PHP82, pos("$this->hid")), "hidden") {
					t.Error("inherited private method exposed")
				}
				if tc.name == "two hosts" && hasCompletion(Completion(v, idx, config.PHP82, pos("$this->uni")), "unique") {
					t.Error("member from only one host exposed")
				}
				for _, member := range []string{"validate", "transport", "prepare"} {
					p := pos("$queue->" + member[:3])
					if hasCompletion(Completion(v, idx, config.PHP82, p), member) || len(Definition(v, idx, p)) != 0 || Hover(v, idx, p) != nil {
						t.Errorf("external union exposes %s", member)
					}
				}
			})
		})
	}
}
