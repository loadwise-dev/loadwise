package syntaxops

import (
	"io"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/engine"
)

func TestServeReleasesNamedSyntaxRun(t *testing.T) {
	if _, err := types(typesInput{Run: "test-session"}); err != nil {
		t.Fatal(err)
	}
	first := latestRun
	if _, err := types(typesInput{Run: "test-session"}); err != nil || first == nil || latestRun != first {
		t.Fatal("consecutive trials did not share the run")
	}
	if err := engine.Serve(strings.NewReader(""), io.Discard); err != nil {
		t.Fatal(err)
	}
	if latestRun != nil {
		t.Fatal("session retained its last typecheck")
	}
}

func TestUnicodeOffsetsAndScopes(t *testing.T) {
	offsets := utf16OffsetsOf("Aá界🍎\xffz")
	want := []int{0, 1, 1, 2, 2, 2, 3, 3, 3, 3, 5, 6, 7}
	for index, units := range want {
		if got := offsets.at(index); got != units {
			t.Fatalf("offset %d: got %d, want %d", index, got, units)
		}
	}
	operation := runOperation([]byte(`{"op":"scopes","file":"a.ts","text":"// 🍎\nfunction outer() { const x = 1; }","locations":[{"line":2,"column":1},{"line":2,"column":26}]}`))
	if operation.Error != "" {
		t.Fatal(operation.Error)
	}
	names := operation.Result.(map[string]any)["scopes"].([][]string)
	if len(names[0]) != 1 || names[0][0] != "outer" || len(names[1]) != 2 || names[1][1] != "x" {
		t.Fatalf("wrong scopes after non-BMP character: %v", names)
	}
}
