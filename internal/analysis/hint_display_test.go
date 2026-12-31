package analysis

import (
	"strings"
	"testing"

	"github.com/weeisc/phplsp/internal/document"
	"github.com/weeisc/phplsp/internal/index"
	"github.com/weeisc/phplsp/internal/lsp"
)

func TestHintPresentation(t *testing.T) {
	withPHP(t, `<?php
namespace Example;
class Bus {
    /**
     * Dispatch a command.
     * @param mixed $command
     * @return mixed
     */
    public static function dispatch($command) {}
    /**
     * Find users.
     * @param int $id User identifier
     * @param array<string, User> $names 可选映射
     * @return User|null Found user
     * @throws \RuntimeException On failure
     * @see \Example\User
     */
    public static function find(int $id, array $names): ?User {}
}
Bus::dispatch((new Bus())->delay(2));
Bus::find(7, []);
`, func(v document.View, idx *index.Index, pos func(string) lsp.Position) {
		h := Hover(v, idx, pos("Bus::dis"))
		if h == nil {
			t.Fatal("missing hover")
		}
		text := h.Contents.Value
		for _, want := range []string{"public static function dispatch($command): mixed", "phplsp", "**Bus**", "**Parameters**", "**Returns**", "Example.php#L9"} {
			if !strings.Contains(text, want) {
				t.Errorf("missing %s: %s", want, text)
			}
		}
		if strings.Contains(text, "@param") || strings.Contains(text, "@return") || strings.Count(text, "Dispatch a command.") != 1 {
			t.Errorf("hover %s", text)
		}
		h = Hover(v, idx, pos("Bus::fi"))
		for _, want := range []string{"User identifier", "array<string, User>", "可选映射", "Found user", "\\RuntimeException", "On failure", "\\Example\\User"} {
			if h == nil || !strings.Contains(h.Contents.Value, want) {
				t.Errorf("missing %s: %+v", want, h)
			}
		}
		sig := SignatureHelp(v, idx, pos("Bus::find(7, "))
		if sig == nil || sig.ActiveParameter != 1 || len(sig.Signatures[0].Parameters) != 2 {
			t.Fatal("missing signature")
		}
		param := sig.Signatures[0].Parameters[1].Documentation
		if param == nil || !strings.Contains(param.Value, "可选映射") {
			t.Errorf("parameter %v", param)
		}
		list := completeStaticMembers(idx, "Example\\Bus", "dis", "", false, false)
		if len(list) != 1 || list[0].Documentation == nil || !strings.Contains(list[0].Documentation.Value, "Dispatch a command.") || strings.Contains(list[0].Documentation.Value, "@return mixed") || list[0].Detail != "dispatch($command): mixed" {
			t.Errorf("completion %+v", list)
		}
	})
}

func TestHintPlacement(t *testing.T) {
	withPHP(t, `<?php
class Job {
    public function __construct(int $companyId, array $items) {}
    public function delay($seconds) {}
    public function run() {
        send((new self($this->companyId, $items))->delay(2));
        pair( /* note */ 1, $this->status);
        pair(1, status: true);
        pair(...$args);
    }
}
function send($command) {}
function pair(int $id, bool $status) {}
`, func(v document.View, idx *index.Index, pos func(string) lsp.Position) {
		sig := SignatureHelp(v, idx, pos("new self($this->companyId, "))
		if sig == nil || sig.ActiveParameter != 1 || !strings.Contains(sig.Signatures[0].Label, "$items") {
			t.Errorf("self signature %+v", sig)
		}
		hints := InlayHints(v, idx, lsp.Range{End: pos("pair(...$args);")})
		var labels []string
		for _, h := range hints {
			if h.Kind == lsp.InlayHintParameter {
				labels = append(labels, h.Label)
			}
		}
		if strings.Join(labels, " ") != "seconds: id: id:" {
			t.Errorf("hints %+v", hints)
		}
	})
}

func TestHintLongDeclarations(t *testing.T) {
	withPHP(t, `<?php
class Bus {
 /** Dispatch jobs.
  * @param array|mixed $jobs
  * @return \Example\PendingDispatch
  */
 public static function dispatchChain($jobs) {}
 public function __construct(
    public int $companyId,
    public array $items = ['a,  b', 'demo'],
 ) {}
}
new Bus(1, []);
`, func(v document.View, idx *index.Index, pos func(string) lsp.Position) {
		h := Hover(v, idx, pos("function dispatchCh"))
		if h == nil || !strings.Contains(h.Contents.Value, "dispatchChain(\n    $jobs\n): PendingDispatch") {
			t.Errorf("chain %+v", h)
		}
		sig := SignatureHelp(v, idx, pos("new Bus(1, "))
		if sig == nil || sig.Signatures[0].Label != "__construct(public int $companyId, public array $items = ['a,  b', 'demo'])" {
			t.Errorf("label %+v", sig)
		}
	})
}
