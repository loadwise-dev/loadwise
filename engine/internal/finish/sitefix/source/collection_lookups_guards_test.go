package source_test

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source/sourcetest"
)

func TestPromiseCombinatorFixKeepsAwaitComments(t *testing.T) {
	text := "async function run() { return Promise.all([await /* first */ readA(), await // second\n readB(), await readC()]); }"
	want := "async function run() { return Promise.all([/* first */ readA(), // second\n readB(), readC()]); }"
	project := sourcetest.NewProject(t, source.BuildersWith(source.Options{Cwd: t.TempDir()}), map[string]string{"a.ts": text})
	fix := project.Build(t, "promise-combinator-serial-await", "a.ts", "all(")
	if fix == nil {
		t.Fatal("expected a fix")
	}
	if got := sitefix.ApplyEdits(text, fix.Edits); got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestKnownReadsFixPreservesCommentsAndGlobalPromise(t *testing.T) {
	for _, test := range []struct {
		prefix string
		trivia string
		offer  bool
	}{
		{"", "", true},
		{"const Promise = client;", "", false},
		{"function unrelated(Promise) {}", "", true},
		{"", "/* keep */", false},
		{"", "// keep\n", false},
	} {
		text := "async function run() { " + test.prefix + "\nconst orders = await " + test.trivia + "readOrders();\nconst users = await readUsers(); }"
		project := sourcetest.NewProject(t, source.BuildersWith(source.Options{Cwd: t.TempDir()}), map[string]string{"a.ts": text})
		fix := project.Build(t, "known-reads-awaited-serially", "a.ts", "readUsers()")
		if (fix != nil) != test.offer {
			t.Errorf("%q: offered=%t, want %t", text, fix != nil, test.offer)
		}
	}
}
