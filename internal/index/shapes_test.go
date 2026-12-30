package index

import (
	"strings"
	"testing"
)

func TestNestedShapeBounds(t *testing.T) {
	sc := NewFileScope()
	for _, bad := range []string{"array{x:int,x:string}", "array{bad:}", "array{a:array{broken:int}", "array{a:string,,b:int}", "array{a:array<int,string}", "array{" + strings.Repeat("int,", 65) + "}"} {
		if got := sc.DocumentedType(bad); got != "" {
			t.Errorf("accepted %s as %s", bad, got)
		}
	}
	doc := "@param array{broken:\n * @param array{ok:int} $second"
	if got := DocType(doc, "@param", "$second"); got != "array{ok:int}" {
		t.Errorf("next tag: %q", got)
	}
	got := CommonFields("array{a:Foo,b:Bar}|array{a?:Bar,c:Foo}")
	if len(got) != 1 || got[0].Key != "a" || !got[0].Optional || got[0].Type != "Foo|Bar" {
		t.Fatalf("%+v", got)
	}
}
