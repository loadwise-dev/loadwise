package jsv_test

import (
	"math"
	"path/filepath"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/golden"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
)

func TestStringifyMatchesJavaScript(t *testing.T) {
	object := jsv.NewObject(
		jsv.Member{Key: "b", Value: 1.0},
		jsv.Member{Key: "a", Value: "x\"<\u2028\x01\n"},
		jsv.Member{Key: "skip", Value: jsv.Undefined},
		jsv.Member{Key: "list", Value: []any{jsv.Undefined, math.NaN(), 1e21, 0.000001, -0.0, 1.5}},
		jsv.Member{Key: "empty", Value: jsv.NewObject()},
	)
	got := jsv.MustStringify(object, 0)
	want := `{"b":1,"a":"x\"<` + "\u2028" + `\u0001\n","list":[null,null,1e+21,0.000001,0,1.5],"empty":{}}`
	if got != want {
		t.Fatalf("got %s\nwant %s", got, want)
	}
	indented := jsv.MustStringify(jsv.NewObject(jsv.Member{Key: "a", Value: []any{1.0, jsv.NewObject()}}), 2)
	if indented != "{\n  \"a\": [\n    1,\n    {}\n  ]\n}" {
		t.Fatalf("indented: %q", indented)
	}
}

func TestParseJSONScalars(t *testing.T) {
	for _, invalid := range []string{
		"{\"version\":01,\"pillars\":{}}", "[-00]", "-.5", "1.", "1.e2", "1e+", "1e--1",
		"\"line\nbreak\"", "\"\\tthen\x00\"", "{\"bad\x1fkey\":1}",
	} {
		if _, err := jsv.Parse(invalid); err == nil {
			t.Errorf("accepted invalid JSON %q", invalid)
		}
	}
	for _, valid := range []string{"0", "-0", "0.75", "-1E-3", "0.1e+2", "1e999", "\"\\t\\u0000\""} {
		if _, err := jsv.Parse(valid); err != nil {
			t.Errorf("rejected %q: %v", valid, err)
		}
	}
}

func TestParseKeepsKeyOrder(t *testing.T) {
	value, err := jsv.Parse(`{"z":1,"a":{"y":[true,null,"\ud83d\ude00\u00e9"]},"z":2}`)
	if err != nil {
		t.Fatal(err)
	}
	if got := jsv.MustStringify(value, 0); got != `{"z":2,"a":{"y":[true,null,"😀é"]}}` {
		t.Fatalf("got %s", got)
	}
}

func TestLargeObjectIndex(t *testing.T) {
	object := jsv.NewObject()
	for index := range 100 {
		object.Set(string(rune('a'+index%26))+strings.Repeat("x", index), float64(index))
	}
	object.Delete("a")
	if object.Len() != 99 || object.Get("bx") != 1.0 || object.Has("a") {
		t.Fatalf("index broken: len %d", object.Len())
	}
	object.Set("bx", 7.0)
	if object.Keys()[0] != "bx" || object.Get("bx") != 7.0 {
		t.Fatal("Set moved or lost an indexed key")
	}
}

// Every recorded JSON report reparses and reserializes to the same bytes.
func TestRoundTripRecordedReports(t *testing.T) {
	root := golden.Root()
	if root == "" {
		t.Skip(golden.RootVariable + " is not set")
	}
	runs, err := golden.Runs(root)
	if err != nil {
		t.Fatal(err)
	}
	checked := 0
	for _, name := range runs {
		if !strings.HasSuffix(name, "/json") && !strings.HasSuffix(name, "/json-all") {
			continue
		}
		run, err := golden.LoadRun(filepath.Join(root, filepath.FromSlash(name)))
		if err != nil {
			t.Fatal(err)
		}
		text := strings.TrimSuffix(run.Stdout, "\n")
		value, err := jsv.Parse(text)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if got := jsv.MustStringify(value, 2); got != text {
			t.Errorf("%s: round trip differs at byte %d", name, firstDifference(got, text))
		}
		checked++
	}
	t.Logf("%d recorded JSON reports round-tripped", checked)
}

func firstDifference(left, right string) int {
	for index := 0; index < len(left) && index < len(right); index++ {
		if left[index] != right[index] {
			return index
		}
	}
	return min(len(left), len(right))
}

func TestQuoteReplacesInvalidUTF8(t *testing.T) {
	if got, want := jsv.Quote("a\xff/b.ts"), "\"a\uFFFD/b.ts\""; got != want {
		t.Errorf("Quote = %q, want %q", got, want)
	}
}

// Millions of nested brackets once overflowed the stack and ended the process.
func TestDeeplyNestedJSONIsAnError(t *testing.T) {
	for _, opener := range []string{"[", `{"a":`} {
		if _, err := jsv.Parse(strings.Repeat(opener, 3_000_000)); err == nil {
			t.Errorf("%q: accepted", opener)
		}
	}
}
