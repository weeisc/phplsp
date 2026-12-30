package analysis

import (
	"testing"

	"github.com/weeisc/phplsp/internal/document"
	"github.com/weeisc/phplsp/internal/lsp"
)

func TestDocumentSymbolsPHP81To83(t *testing.T) {
	code := `<?php
namespace App\Domain;

enum Status: string {
    case Pending = 'pending';
    case Active = 'active';
}

readonly class User {
    public final const string VERSION = '1.0';
    public string $email;

    public function __construct(
        public readonly string $name,
    ) {}

    #[Override]
    public function label(): string {
        return $this->name;
    }
}

function helper(): never {
    throw new \RuntimeException('stop');
}
`

	mgr, err := document.NewManager(document.EncodingUTF16)
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	defer mgr.CloseAll()

	uri := "file:///project/User.php"
	mgr.Open(uri, 1, code)

	var diags []lsp.Diagnostic
	var symbols []lsp.DocumentSymbol
	ok := mgr.WithDocument(uri, func(v document.View) {
		diags = SyntaxDiagnostics(v)
		symbols = DocumentSymbols(v)
	})
	if !ok {
		t.Fatal("document not found")
	}
	if len(diags) != 0 {
		t.Fatalf("expected 0 diagnostics, got %+v", diags)
	}

	if len(symbols) != 1 || symbols[0].Kind != lsp.SymbolNamespace || symbols[0].Name != `App\Domain` {
		t.Fatalf("expected single namespace symbol App\\Domain, got %+v", symbols)
	}

	nsChildren := symbols[0].Children
	if len(nsChildren) != 3 {
		t.Fatalf("expected 3 declarations in namespace, got %d: %+v", len(nsChildren), nsChildren)
	}

	// Enum Status with 2 cases.
	enumSym := nsChildren[0]
	if enumSym.Name != "Status" || enumSym.Kind != lsp.SymbolEnum || enumSym.Detail != ": string" {
		t.Fatalf("unexpected enum symbol: %+v", enumSym)
	}
	if len(enumSym.Children) != 2 || enumSym.Children[0].Kind != lsp.SymbolEnumMember || enumSym.Children[0].Name != "Pending" {
		t.Fatalf("unexpected enum children: %+v", enumSym.Children)
	}

	// Class User with const, property, __construct (with promoted property), label.
	classSym := nsChildren[1]
	if classSym.Name != "User" || classSym.Kind != lsp.SymbolClass {
		t.Fatalf("unexpected class symbol: %+v", classSym)
	}
	if len(classSym.Children) != 4 {
		t.Fatalf("expected 4 class members (VERSION, $email, __construct, label), got %d: %+v", len(classSym.Children), classSym.Children)
	}
	if classSym.Children[0].Name != "VERSION" || classSym.Children[0].Kind != lsp.SymbolConstant || classSym.Children[0].Detail != "string" {
		t.Fatalf("unexpected const symbol: %+v", classSym.Children[0])
	}
	if classSym.Children[1].Name != "$email" || classSym.Children[1].Kind != lsp.SymbolProperty {
		t.Fatalf("unexpected property symbol: %+v", classSym.Children[1])
	}
	ctor := classSym.Children[2]
	if ctor.Name != "__construct" || ctor.Kind != lsp.SymbolConstructor {
		t.Fatalf("unexpected constructor symbol: %+v", ctor)
	}
	if len(ctor.Children) != 1 || ctor.Children[0].Name != "$name" || ctor.Children[0].Kind != lsp.SymbolProperty {
		t.Fatalf("unexpected promoted property under __construct: %+v", ctor.Children)
	}
	if classSym.Children[3].Name != "label" || classSym.Children[3].Kind != lsp.SymbolMethod {
		t.Fatalf("unexpected method symbol: %+v", classSym.Children[3])
	}

	// Function helper.
	fnSym := nsChildren[2]
	if fnSym.Name != "helper" || fnSym.Kind != lsp.SymbolFunction {
		t.Fatalf("unexpected function symbol: %+v", fnSym)
	}
}

func TestIncrementalEditAndSyntaxDiagnostics(t *testing.T) {
	mgr, err := document.NewManager(document.EncodingUTF16)
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	defer mgr.CloseAll()

	uri := "file:///test.php"
	mgr.Open(uri, 1, "<?php\nclass A {\n    public function f(User $u): void {\n        $u->ping();\n    }\n}\n")

	var diags []lsp.Diagnostic
	mgr.WithDocument(uri, func(v document.View) {
		diags = SyntaxDiagnostics(v)
	})
	if len(diags) != 0 {
		t.Fatalf("expected 0 diagnostics initially, got %+v", diags)
	}

	// Delete "ping();" -> leaves "$u->"
	changed := mgr.Change(uri, 2, []lsp.TextDocumentContentChangeEvent{
		{
			Range: &lsp.Range{
				Start: lsp.Position{Line: 3, Character: 12},
				End:   lsp.Position{Line: 3, Character: 19},
			},
			Text: "",
		},
	})
	if !changed {
		t.Fatal("Change returned false")
	}

	var symbols []lsp.DocumentSymbol
	mgr.WithDocument(uri, func(v document.View) {
		diags = SyntaxDiagnostics(v)
		symbols = DocumentSymbols(v)
	})
	if len(diags) == 0 {
		t.Fatal("expected syntax diagnostic after incomplete '$u->'")
	}
	// Outer class and method symbols must survive error recovery.
	if len(symbols) != 1 || symbols[0].Name != "A" || len(symbols[0].Children) != 1 || symbols[0].Children[0].Name != "f" {
		t.Fatalf("expected intact outline during syntax error, got %+v", symbols)
	}
}
