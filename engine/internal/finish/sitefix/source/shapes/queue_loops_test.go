package shapes

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source/sourcetest"
)

func TestQueueFixPreservesBindingsCommentsAndOptionalCalls(t *testing.T) {
	for _, test := range []struct {
		body  string
		offer bool
	}{
		{"for (const item of items) { await queue.add('x', item); }", true},
		{"for (let item of items) { await queue.add('x', item); }", true},
		{"for (var item of items) { await queue.add('x', item); } return item;", false},
		{"for (const item of items) { var last = item; await queue.add('x', last); } return last;", false},
		{"for (const item of items) { const last = item; await queue.add('x', last); }", true},
		{"for (const item of items) { await queue?.add('x', item); }", false},
		{"for (const item of items) { await queue.add?.('x', item); }", false},
		{"for (const item of items) { await queue.add('x', item); ++count; /* recorded */ }", false},
		{"await Promise.all(items.map(item => queue.add('x', item)));", true},
		{"await Promise.all(items.map(item => queue?.add('x', item)));", false},
		{"await Promise.all(items.map(item => queue.add?.('x', item)));", false},
		{"await Promise.all?.(items.map(item => queue.add('x', item)));", false},
		{"await Promise.all(items.map?.(item => queue.add('x', item)));", false},
		{"const Promise = custom; await Promise.all(items.map(item => queue.add('x', item)));", false},
		{"await Promise.all(items.map(item => /* keep */ queue.add('x', item)));", false},
		{"await Promise.all(items.map(item => queue.add('x', /* keep */ item)));", false},
		{"await Promise.all(items.map(item => queue.add('https://example.org', item)));", true},
	} {
		text := "async function run(items: string[]) { " + test.body + " }"
		project := sourcetest.NewProject(t, Builders(), map[string]string{"a.ts": text})
		fix := project.Build(t, "queue-add-in-loop", "a.ts", "add", jsv.Member{Key: "collectionKind", Value: "array"})
		if (fix != nil) != test.offer {
			t.Errorf("%s: offered=%t, want %t", test.body, fix != nil, test.offer)
		}
	}
}

func TestQueueFixRequiresGlobalArrayForIterables(t *testing.T) {
	for _, prefix := range []string{"", "const Array = custom;"} {
		text := prefix + "async function run(items: Set<string>) { for (const item of items) { await queue.add('x', item); } }"
		project := sourcetest.NewProject(t, Builders(), map[string]string{"a.ts": text})
		fix := project.Build(t, "queue-add-in-loop", "a.ts", "add", jsv.Member{Key: "collectionKind", Value: "iterable"})
		if (fix != nil) != (prefix == "") {
			t.Errorf("%s: offered=%t", text, fix != nil)
		}
	}
}
