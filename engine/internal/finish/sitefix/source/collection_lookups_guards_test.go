package source_test

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source/sourcetest"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
)

func TestFindMapOptionalProbeInStrictPackage(t *testing.T) {
	const text = `export function collect(rows: {id: string}[], inputs: {id?: string}[]) {
  return inputs.map(input => rows.find(row => row.id === input.id));
}
`
	project := sourcetest.NewProject(t, source.Builders(), map[string]string{"lookup.ts": text})
	for _, sample := range []struct {
		key   string
		infer bool
	}{
		{"string", true},
		{"string | undefined", false},
	} {
		facts := jsv.Member{Key: "findLookup", Value: jsv.NewObject(
			jsv.Member{Key: "keyType", Value: sample.key}, jsv.Member{Key: "inferKey", Value: sample.infer},
			jsv.Member{Key: "numericKey", Value: false}, jsv.Member{Key: "eager", Value: true},
		)}
		fix := project.Build(t, "array-repeated-find", "lookup.ts", "find(", facts)
		if fix == nil {
			t.Fatal("expected a Map lookup")
		}
		edited := sitefix.ApplyEdits(text, fix.Edits)
		strict := testprogram.New(t, map[string]string{"lookup.ts": edited})
		errors := strict.Checker.GetDiagnostics(t.Context(), strict.File(t, "lookup.ts"))
		if sample.infer {
			if len(errors) != 1 || errors[0].Code() != 2345 {
				t.Errorf("inferred string key should reject the optional argument, got %v", errors)
			}
		} else if len(errors) != 0 {
			t.Errorf("explicit optional key: %v\n%s", errors, edited)
		}
	}
}

func TestRepeatedFindDoesNotCacheMutatedKeys(t *testing.T) {
	facts := jsv.Member{Key: "findLookup", Value: jsv.NewObject(
		jsv.Member{Key: "keyType", Value: "number"}, jsv.Member{Key: "inferKey", Value: true},
		jsv.Member{Key: "numericKey", Value: true}, jsv.Member{Key: "eager", Value: true},
	)}
	for _, sample := range []struct {
		use   string
		offer bool
	}{
		{"hit.id++;", false},
		{"--hit.id;", false},
		{"hit.id = 0;", false},
		{"hit['id'] += 1;", false},
		{"delete (hit as Partial<typeof hit>).id;", false},
		{"const alias = hit; const move = () => alias.id++; move();", false},
		{"const key = 'id'; hit[key] = 0;", false},
		{"Object.assign(hit, { id: 0 });", false},
		{"const alias = hit; Object.assign(alias, { count: 1 }, { id: 0 });", false},
		{"const patch = { id: 0 }; Object['assign'](hit, patch);", false},
		{"const update = Object.assign; update(hit, { id: 0 });", false},
		{"Object.assign(hit, { count: 1 });", true},
		{"const copy = Object.assign({}, hit, { id: 0 });", true},
		{"const output: unknown[] = []; output[0] = hit;", true},
		{"if (!hit.id) return false;", true},
		{"hit.count++;", true},
		{"hit['count'] = 0;", true},
	} {
		t.Run(sample.use, func(t *testing.T) {
			// With ids [1, 1], changing the first matching id must affect the second search.
			text := `export function collect(rows: {id: number, count: number}[], ids: number[]) {
  return ids.map(id => {
    const hit = rows.find(row => row.id === id);
    if (!hit) return false;
    ` + sample.use + `
    return true;
  });
}
`
			project := sourcetest.NewProject(t, source.Builders(), map[string]string{"a.ts": text})
			fix := project.Build(t, "array-repeated-find", "a.ts", "find(", facts)
			if (fix != nil) != sample.offer {
				t.Fatalf("offered=%t, want %t", fix != nil, sample.offer)
			}
			if fix != nil && !strings.Contains(sitefix.ApplyEdits(text, fix.Edits), ".get(id)") {
				t.Error("expected an indexed lookup")
			}
		})
	}
}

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
