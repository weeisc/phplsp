package analysis

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/weeisc/phplsp/internal/config"
	"github.com/weeisc/phplsp/internal/document"
	"github.com/weeisc/phplsp/internal/index"
	"github.com/weeisc/phplsp/internal/lsp"
)

func TestVendorAutoloadLazyLoading(t *testing.T) {
	dir := t.TempDir()
	mustWrite := func(rel, content string) string {
		full := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		return config.PathToURI(full)
	}

	mustWrite("composer.json", `{"require":{"php":"^8.2"}}`)
	mustWrite("vendor/composer/autoload_psr4.php", `<?php
$vendorDir = dirname(__DIR__);
$baseDir = dirname($vendorDir);
return array(
    'FakeVendor\\' => array($vendorDir . '/fake/pkg/src'),
);
`)
	mustWrite("vendor/composer/autoload_classmap.php", `<?php
$vendorDir = dirname(__DIR__);
$baseDir = dirname($vendorDir);
return array(
    'FakeMap\\HelperTrait' => $vendorDir . '/fake/map/HelperTrait.php',
);
`)
	traitURI := mustWrite("vendor/fake/map/HelperTrait.php", `<?php
namespace FakeMap;
trait HelperTrait {
    public static function factory(): string { return 'ok'; }
}
`)
	pkgURI := mustWrite("vendor/fake/pkg/src/BaseModel.php", `<?php
namespace FakeVendor;
class BaseModel {
    use \FakeMap\HelperTrait;
}
`)

	cfg := config.Load(config.PathToURI(dir), nil)
	idx := index.New(cfg, document.EncodingUTF16)
	// Workspace scan skips vendor/ by default, so initially 0 files indexed.
	if n := idx.IndexWorkspace(); n != 0 {
		t.Fatalf("expected 0 scanned workspace files, got %d", n)
	}

	// Lazy lookup resolves BaseModel via vendor PSR-4 AND factory() via vendor classmap trait!
	sym := idx.FindType(`FakeVendor\BaseModel`)
	if sym == nil || document.NormalizeURI(sym.URI) != document.NormalizeURI(pkgURI) {
		t.Fatalf("expected vendor PSR-4 lazy load for FakeVendor\\BaseModel, got %+v", sym)
	}
	m := idx.FindMethod(`FakeVendor\BaseModel`, "factory")
	if m == nil || document.NormalizeURI(m.URI) != document.NormalizeURI(traitURI) {
		t.Fatalf("expected vendor classmap trait method factory(), got %+v", m)
	}
}

func TestDocumentHighlightReferencesAndInlayHints(t *testing.T) {
	dir := t.TempDir()
	mustWrite := func(rel, content string) string {
		full := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		return config.PathToURI(full)
	}

	mustWrite("composer.json", `{"require":{"php":"^8.2"},"autoload":{"psr-4":{"App\\":"src/"}}}`)
	userCode := `<?php
namespace App;
class User {
    public function greet(string $prefix, bool $excited): string {
        $msg = $prefix . '!';
        return $excited ? strtoupper($msg) : $msg;
    }
}
`
	callerCode := `<?php
namespace App;
function run(User $u): string {
    return $u->greet('Hi', true);
}
`
	userURI := mustWrite("src/User.php", userCode)
	callerURI := mustWrite("src/Caller.php", callerCode)

	cfg := config.Load(config.PathToURI(dir), nil)
	idx := index.New(cfg, document.EncodingUTF16)
	idx.IndexWorkspace()

	mgr, err := document.NewManager(document.EncodingUTF16)
	if err != nil {
		t.Fatal(err)
	}
	defer mgr.CloseAll()
	mgr.Open(userURI, 1, userCode)
	mgr.Open(callerURI, 1, callerCode)

	// 1. documentHighlight on `$msg` in User.php -> 3 occurrences (1 write, 2 reads).
	var hls []lsp.DocumentHighlight
	mgr.WithDocument(userURI, func(v document.View) {
		hls = DocumentHighlight(v, lsp.Position{Line: 4, Character: 10})
	})
	if len(hls) != 3 {
		t.Fatalf("expected 3 highlights for $msg, got %d: %+v", len(hls), hls)
	}
	if hls[0].Kind != lsp.HighlightWrite {
		t.Fatalf("expected first $msg highlight to be Write, got %+v", hls[0])
	}

	// 2. cross-file references on `greet` in Caller.php (includeDecl=true -> User.php + Caller.php).
	openBufs := mgr.OpenSnapshots()
	var refs []lsp.Location
	mgr.WithDocument(callerURI, func(v document.View) {
		refs = References(v, idx, lsp.Position{Line: 3, Character: 17}, true, openBufs)
	})
	if len(refs) < 2 {
		t.Fatalf("expected >= 2 references (decl + call) for greet, got %+v", refs)
	}

	// 3. inlayHint on `$u->greet('Hi', true)` -> `prefix:` and `excited:`.
	var hints []lsp.InlayHint
	mgr.WithDocument(callerURI, func(v document.View) {
		hints = InlayHints(v, idx, lsp.Range{
			Start: lsp.Position{Line: 0, Character: 0},
			End:   lsp.Position{Line: 5, Character: 0},
		})
	})
	if len(hints) != 2 || hints[0].Label != "prefix:" || hints[1].Label != "excited:" {
		t.Fatalf("expected inlay hints [prefix:, excited:], got %+v", hints)
	}
}
