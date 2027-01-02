package sharedmisc

import (
	"slices"
	"strings"
	"testing"
)

func TestCallerNamesWrappedCalls(t *testing.T) {
	const text = `first(); service.load!(rows); report /* detail */ <Key>(rows);
		service.load!(more); (service.list!)(key); fetch?. // note
		(id); lookup /* note */ !?.(id); last();
		(grouped)(ids); (traced /* note */)(ids); ((twice))?.(ids);
		notEqual !== 0; different != null; property!: string; value!; ratio / divisor;
		reference /* note */; unrelated // note
		= other; object /* note */ .method();`
	// The text inventory also sees "note" followed by a newline and "(".
	// The graph checks actual call sites against the AST.
	want := []string{"first", "load", "report", "list", "fetch", "note", "lookup", "last", "grouped", "traced", "twice", "method"}
	if got := CallerNames("controller.ts", text).Values(); !slices.Equal(got, want) {
		t.Errorf("wrapped calls = %q, want %q", got, want)
	}
	long := "service.read /*" + strings.Repeat("trace ", 1000) + "*/ (id);"
	if !CallerNames("controller.ts", long).Has("read") {
		t.Error("lost a candidate behind a long comment")
	}
}

func BenchmarkCallerInventorySyntax(b *testing.B) {
	for _, sample := range []struct{ name, line string }{
		{"noMatch", "const quantity = item.amount / divisor; const active = amount !== limit;\n"},
		{"ordinary", "load(input); service.save(item); client.send<Result>(id); emit?.(item);\n"},
		{"dense", "load!(input); service.save /* trace */ (item); (client.send!)(id); emit?.(item);\n"},
		{"grouped", "(load)(input); wrap(value)(item); (client.send /*note*/)(id); (emit)?.(item);\n"},
		{"comments", "value // more // more // more // more // more // more // more // more\n"},
	} {
		b.Run(sample.name, func(b *testing.B) {
			text := strings.Repeat(sample.line, 256)
			b.SetBytes(int64(len(text)))
			b.ReportAllocs()
			for b.Loop() {
				CallerNames("controller.ts", text)
			}
		})
	}
}
