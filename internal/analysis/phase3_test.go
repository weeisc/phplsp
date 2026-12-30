package analysis

import (
	"strings"
	"testing"

	"github.com/weeisc/phplsp/internal/config"
	"github.com/weeisc/phplsp/internal/document"
	"github.com/weeisc/phplsp/internal/index"
	"github.com/weeisc/phplsp/internal/lsp"
)

func TestCompletionMembersEnumAndAutoImport(t *testing.T) {
	cfg := config.Default()
	cfg.PHPVersion = config.PHP83
	idx := index.New(cfg, document.EncodingUTF16)

	mgr, err := document.NewManager(document.EncodingUTF16)
	if err != nil {
		t.Fatal(err)
	}
	defer mgr.CloseAll()

	// Seed User and backed Status enum into the index.
	userCode := `<?php
namespace App\Models;

enum Status: string {
    case Active = 'active';
}

class User {
    public string $email;
    public function greet(string $prefix): string {
        return $prefix . $this->email;
    }
    public static function guest(): self {
        return new self();
    }
}
`
	mgr.Open("file:///User.php", 1, userCode)
	mgr.WithDocument("file:///User.php", func(v document.View) {
		idx.UpdateDocument(v)
	})

	// 1. Instance member completion on incomplete `$user->`
	code1 := `<?php
namespace App\Http;

use App\Models\User;

class Ctrl {
    public function run(User $user): void {
        $user->
    }
}
`
	mgr.Open("file:///Ctrl.php", 1, code1)
	var list lsp.CompletionList
	mgr.WithDocument("file:///Ctrl.php", func(v document.View) {
		list = Completion(v, idx, cfg.PHPVersion, lsp.Position{Line: 7, Character: 15})
	})
	if !hasCompletion(list, "greet") || !hasCompletion(list, "email") || !hasCompletion(list, "guest") {
		t.Fatalf("expected greet, email, and static guest on $user->, got %+v", list.Items)
	}
	for _, it := range list.Items {
		if it.Label == "guest" && it.InsertText != "guest()" {
			t.Fatalf("expected guest completion InsertText to be 'guest()', got %+v", it)
		}
		if it.Label == "greet" && it.InsertText != "greet($1)" {
			t.Fatalf("expected greet completion InsertText to be 'greet($1)', got %+v", it)
		}
	}

	// 2. Backed enum completion on `Status::` includes Active, cases, from, tryFrom.
	code2 := `<?php
namespace App\Http;

use App\Models\Status;

function check(): void {
    Status::
}
`
	mgr.Open("file:///EnumCheck.php", 1, code2)
	mgr.WithDocument("file:///EnumCheck.php", func(v document.View) {
		list = Completion(v, idx, cfg.PHPVersion, lsp.Position{Line: 6, Character: 12})
	})
	for _, want := range []string{"Active", "cases", "from", "tryFrom"} {
		if !hasCompletion(list, want) {
			t.Fatalf("expected %q on backed enum Status::, got %+v", want, list.Items)
		}
	}

	// 3. Auto-import `use App\Models\User;` when completing `Us` in another namespace.
	code3 := `<?php
namespace App\Services;

function make(): void {
    new Us
}
`
	mgr.Open("file:///Svc.php", 1, code3)
	mgr.WithDocument("file:///Svc.php", func(v document.View) {
		list = Completion(v, idx, cfg.PHPVersion, lsp.Position{Line: 4, Character: 10})
	})
	var foundUser *lsp.CompletionItem
	for i := range list.Items {
		if list.Items[i].Label == "User" {
			foundUser = &list.Items[i]
			break
		}
	}
	if foundUser == nil || len(foundUser.AdditionalTextEdits) != 1 || !strings.Contains(foundUser.AdditionalTextEdits[0].NewText, `use App\Models\User;`) {
		t.Fatalf("expected User completion with auto-import use edit, got %+v", foundUser)
	}
}

func TestVersionFilteredBuiltinsAndSignatureHelp(t *testing.T) {
	cfg81 := config.Default()
	cfg81.PHPVersion = config.PHP81
	idx81 := index.New(cfg81, document.EncodingUTF16)

	cfg83 := config.Default()
	cfg83.PHPVersion = config.PHP83
	idx83 := index.New(cfg83, document.EncodingUTF16)

	if idx81.FindFunction([]string{"json_validate"}) != nil {
		t.Fatal("json_validate must NOT be present in PHP 8.1 builtins")
	}
	if idx81.FindFunction([]string{"array_is_list"}) == nil {
		t.Fatal("array_is_list MUST be present in PHP 8.1 builtins")
	}
	if idx83.FindFunction([]string{"json_validate"}) == nil {
		t.Fatal("json_validate MUST be present in PHP 8.3 builtins")
	}

	mgr, err := document.NewManager(document.EncodingUTF16)
	if err != nil {
		t.Fatal(err)
	}
	defer mgr.CloseAll()

	// Positional second parameter + PHP 8.0 named argument.
	code := "<?php\nstr_contains('hello', 'e');\nstr_contains(needle: 'e');\n"
	mgr.Open("file:///sig.php", 1, code)
	var h1, h2 *lsp.SignatureHelp
	mgr.WithDocument("file:///sig.php", func(v document.View) {
		h1 = SignatureHelp(v, idx83, lsp.Position{Line: 1, Character: 23})
		h2 = SignatureHelp(v, idx83, lsp.Position{Line: 2, Character: 22})
	})
	if h1 == nil || h1.ActiveParameter != 1 {
		t.Fatalf("expected positional activeParameter=1, got %+v", h1)
	}
	if h2 == nil || h2.ActiveParameter != 1 {
		t.Fatalf("expected named argument needle: -> activeParameter=1, got %+v", h2)
	}
}

func TestSemanticDiagnosticsOverrideAndReadonly(t *testing.T) {
	code := `<?php
class Base {
    public function ok(): void {}
}

class Child extends Base {
    public readonly string $id;

    public function __construct(string $id) {
        $this->id = $id;
    }

    public function __clone(): void {
        $this->id = 'cloned';
    }

    public function mutate(): void {
        $this->id = 'bad';
    }

    #[Override]
    public function ok(): void {}

    #[Override]
    public function typo(): void {}
}
`
	mgr, err := document.NewManager(document.EncodingUTF16)
	if err != nil {
		t.Fatal(err)
	}
	defer mgr.CloseAll()

	uri := "file:///sem.php"
	mgr.Open(uri, 1, code)

	cfg82 := config.Default()
	cfg82.PHPVersion = config.PHP82
	idx82 := index.New(cfg82, document.EncodingUTF16)
	mgr.WithDocument(uri, func(v document.View) {
		idx82.UpdateDocument(v)
	})

	var d82, d83 []lsp.Diagnostic
	mgr.WithDocument(uri, func(v document.View) {
		d82 = SemanticDiagnostics(v, idx82, config.PHP82)
		d83 = SemanticDiagnostics(v, idx82, config.PHP83)
	})

	// Under PHP 8.2: __clone readonly write + mutate readonly write + #[Override] typo = 3 diagnostics.
	if len(d82) != 3 {
		t.Fatalf("expected 3 semantic diagnostics under PHP 8.2, got %d: %+v", len(d82), d82)
	}
	// Under PHP 8.3: __clone readonly write is ALLOWED -> mutate + #[Override] typo = 2 diagnostics.
	if len(d83) != 2 {
		t.Fatalf("expected 2 semantic diagnostics under PHP 8.3, got %d: %+v", len(d83), d83)
	}
}

func hasCompletion(list lsp.CompletionList, label string) bool {
	for _, it := range list.Items {
		if it.Label == label {
			return true
		}
	}
	return false
}
