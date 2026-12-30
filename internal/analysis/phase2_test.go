package analysis

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/weeisc/phplsp/internal/config"
	"github.com/weeisc/phplsp/internal/document"
	"github.com/weeisc/phplsp/internal/index"
	"github.com/weeisc/phplsp/internal/lsp"
)

func TestVersionDiagnostics(t *testing.T) {
	code := `<?php
trait T {
    public const X = 1;
}

readonly class C {
    public const string NAME = 'c';
    public private(set) string $p {
        get => $this->p;
    }
    public function f((A&B)|null $x): true {
        $k = 'NAME';
        echo self::{$k};
        $a = new self()->p;
        $b = new readonly class {};
        return true;
    }
    public function okUnion(string|false|null $v): string|null {
        return $v ?: null;
    }
}
`
	mgr, err := document.NewManager(document.EncodingUTF16)
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	defer mgr.CloseAll()

	uri := "file:///version.php"
	mgr.Open(uri, 1, code)

	var d81, d82, d83, d84 []lsp.Diagnostic
	mgr.WithDocument(uri, func(v document.View) {
		d81 = VersionDiagnostics(v, config.PHP81)
		d82 = VersionDiagnostics(v, config.PHP82)
		d83 = VersionDiagnostics(v, config.PHP83)
		d84 = VersionDiagnostics(v, config.PHP84)
	})

	// PHP 8.1 must flag 8.2 (trait const, readonly class, DNF, true) + 8.3 (typed const, dynamic const, anon readonly) + 8.4 (asymmetric visibility, hooks, new without parens).
	if len(d81) < 9 {
		t.Fatalf("expected >= 9 diagnostics for PHP 8.1, got %d: %+v", len(d81), d81)
	}
	for _, d := range d81 {
		if strings.Contains(d.Message, "standalone 'false'") || strings.Contains(d.Message, "standalone 'null'") {
			t.Fatalf("union false/null (PHP 8.0) must not be flagged as 8.2: %+v", d)
		}
	}

	// PHP 8.2 should still flag 8.3 and 8.4 features only.
	if len(d82) >= len(d81) {
		t.Fatalf("expected fewer diagnostics for PHP 8.2 (%d) than 8.1 (%d)", len(d82), len(d81))
	}
	for _, d := range d82 {
		if strings.Contains(d.Message, "requires PHP 8.2+") {
			t.Fatalf("PHP 8.2 feature flagged under target 8.2: %+v", d)
		}
	}

	// PHP 8.3 should only flag 8.4 features.
	if len(d83) != 3 {
		t.Fatalf("expected 3 PHP 8.4 diagnostics for target 8.3, got %d: %+v", len(d83), d83)
	}

	// PHP 8.4 should have 0 diagnostics.
	if len(d84) != 0 {
		t.Fatalf("expected 0 diagnostics for PHP 8.4, got %+v", d84)
	}
}

func TestCrossFileDefinitionHoverAndWorkspaceSymbol(t *testing.T) {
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

	mustWrite("composer.json", `{"require":{"php":"^8.1"},"autoload":{"psr-4":{"App\\":"src/"}}}`)
	userURI := mustWrite("src/Models/User.php", `<?php
namespace App\Models;

/**
 * Domain user entity.
 */
class User {
    public function __construct(public readonly string $name) {}

    /**
     * Greet the user.
     */
    public function greet(): string {
        return "hi " . $this->name;
    }
}
`)
	ctrlCode := `<?php
namespace App\Http;

use App\Models\User;

class UserController {
    public function show(User $user): string {
        $alias = new User('alice');
        $alias->greet();
        return $user->greet();
    }
}
`
	ctrlURI := mustWrite("src/Http/UserController.php", ctrlCode)

	cfg := config.Load(config.PathToURI(dir), nil)
	if cfg.PHPVersion != config.PHP81 {
		t.Fatalf("expected composer.json PHP 8.1 detection, got %s", cfg.PHPVersion)
	}

	idx := index.New(cfg, document.EncodingUTF16)
	if n := idx.IndexWorkspace(); n != 2 {
		t.Fatalf("expected 2 indexed PHP files, got %d", n)
	}

	// workspace/symbol
	found := idx.SearchSymbols("greet", 20)
	if len(found) != 1 || found[0].Name != "greet" || found[0].ContainerName != `App\Models\User` {
		t.Fatalf("unexpected workspace/symbol results: %+v", found)
	}

	mgr, err := document.NewManager(document.EncodingUTF16)
	if err != nil {
		t.Fatal(err)
	}
	defer mgr.CloseAll()
	mgr.Open(ctrlURI, 1, ctrlCode)

	var useDefs, methodDefs []lsp.Location
	var hover *lsp.Hover
	mgr.WithDocument(ctrlURI, func(v document.View) {
		// Line 3: "use App\Models\User;" -> cursor on "User"
		useDefs = Definition(v, idx, lsp.Position{Line: 3, Character: 16})
		// Line 9: "        return $user->greet();" -> cursor on "greet"
		methodDefs = Definition(v, idx, lsp.Position{Line: 9, Character: 23})
		hover = Hover(v, idx, lsp.Position{Line: 9, Character: 23})
	})

	if len(useDefs) != 1 || document.NormalizeURI(useDefs[0].URI) != document.NormalizeURI(userURI) {
		t.Fatalf("expected use import definition in User.php, got %+v", useDefs)
	}
	if len(methodDefs) != 1 || document.NormalizeURI(methodDefs[0].URI) != document.NormalizeURI(userURI) || methodDefs[0].Range.Start.Line != 12 {
		t.Fatalf("expected greet() definition at User.php line 13, got %+v", methodDefs)
	}
	if hover == nil || !strings.Contains(hover.Contents.Value, "Greet the user.") || !strings.Contains(hover.Contents.Value, "greet(): string") {
		t.Fatalf("unexpected hover content: %+v", hover)
	}
}
