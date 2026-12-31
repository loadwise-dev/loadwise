package yamlkit

import (
	"strings"
	"testing"
)

func TestErrorTokenDoesNotAddAnIndentError(t *testing.T) {
	doc := ParseDocument("x:\n  a: [a\n  - b\n", NewOptions())
	want := []ErrorCode{CodeBadIndent, CodeMultilineImplicit, CodeUnexpectedToken, CodeMissingChar}
	if len(doc.Errors) != len(want) {
		t.Fatalf("errors = %+v", doc.Errors)
	}
	for index, code := range want {
		if doc.Errors[index].Code != code {
			t.Fatalf("error %d = %s, want %s", index, doc.Errors[index].Code, code)
		}
	}
}

func TestRepeatedAliasesToEmptyCollections(t *testing.T) {
	limit := 1
	for _, collection := range []string{"[]", "{}", "[[], {}]"} {
		doc := parseWorkflow(t, "item: &item "+collection+"\nrefs: [*item, *item, *item]\n")
		if _, err := doc.ToJS(&ToJSOptions{MaxAliasCount: &limit}); err != nil {
			t.Errorf("aliases of %s should have zero cost: %v", collection, err)
		}
	}
	doc := parseWorkflow(t, "item: &item [one]\nrefs: [*item]\n")
	if _, err := doc.ToJS(&ToJSOptions{MaxAliasCount: &limit}); err == nil {
		t.Fatal("nonempty alias should exceed the limit")
	}
}

// npm yaml rejects this document too: the first *cycle costs zero only because *shared was not counted yet.
func TestAliasInsideItsOwnAnchorIsCountedAgain(t *testing.T) {
	limit := 10
	source := "shared: &shared [one]\ncycle: &cycle [*cycle, *shared]\nrefs: [" + strings.Repeat("*cycle, ", limit) + "*cycle]\n"
	if _, err := parseWorkflow(t, source).ToJS(&ToJSOptions{MaxAliasCount: &limit}); err == nil {
		t.Fatal("repeated aliases of a self-referencing anchor should exceed the limit")
	}
}

func TestAliasCostsStayLocalToEachConversion(t *testing.T) {
	doc := parseWorkflow(t, "empty: &empty []\nfull: &full [one]\nrefs: [*empty, *empty, *full, *full]\n")
	for _, limit := range []int{3, 2, 3} {
		_, err := doc.ToJS(&ToJSOptions{MaxAliasCount: &limit})
		if (err != nil) != (limit < 3) {
			t.Errorf("alias limit %d: %v", limit, err)
		}
	}
}

func TestLongFlowCollectionKey(t *testing.T) {
	value := strings.Repeat("a", 78)
	doc := parseWorkflow(t, "? { a: { b: "+value+" } }\n: 1\n")
	key := AsMap(doc.Contents).Items[0].Key
	want := "{\n  a:\n    {\n      b: " + value + "\n    }\n}"
	if got := nodeFlowString(key); got != want {
		t.Fatalf("key = %q, want %q", got, want)
	}
}

func parseWorkflow(t *testing.T, source string) *Document {
	t.Helper()
	options := NewOptions()
	options.PrettyErrors = false
	doc := ParseDocument(source, options)
	if len(doc.Errors) > 0 {
		t.Fatalf("unexpected errors: %v", doc.Errors)
	}
	return doc
}

func TestGetAndPositions(t *testing.T) {
	doc := parseWorkflow(t, "name: build\njobs:\n  test:\n    steps:\n      - run: echo \"hi\"\n")
	root := AsMap(doc.Contents)
	if root == nil || root.Flow {
		t.Fatalf("root is not a block map")
	}
	if got := doc.Get("name", false); got != "build" {
		t.Fatalf("name = %v", got)
	}
	name := AsScalar(doc.Get("name", true))
	if name.Range != [3]int{6, 11, 12} || name.Type != ScalarPlain {
		t.Fatalf("name scalar = %+v", name)
	}
	steps := GetIn(root, []any{"jobs", "test", "steps"}, true)
	seq := AsSeq(steps.(Node))
	if seq == nil || len(seq.Items) != 1 {
		t.Fatalf("steps = %v", steps)
	}
	run := AsScalar(AsMap(seq.Items[0]).Get("run", true))
	if run.Value != "echo \"hi\"" || run.Range[0] != 50 {
		t.Fatalf("run = %+v", run)
	}
	if doc.Has("missing") || !doc.Has("jobs") {
		t.Fatalf("has is wrong")
	}
}

func TestAnchorsAndAliases(t *testing.T) {
	doc := parseWorkflow(t, "base: &b\n  a: 1\ncopy: *b\n")
	alias := AsAlias(AsMap(doc.Contents).Get("copy", true).(Node))
	resolved := alias.Resolve(doc)
	if resolved == nil || resolved.Base().Anchor != "b" {
		t.Fatalf("alias did not resolve: %v", resolved)
	}
	value, err := doc.ToJS(nil)
	if err != nil {
		t.Fatal(err)
	}
	copied, _ := value.(*Object).Get("copy")
	original, _ := value.(*Object).Get("base")
	if copied != original {
		t.Fatalf("alias should share the anchored object")
	}
}

func TestMergeKeyIsPlainKey(t *testing.T) {
	doc := parseWorkflow(t, "base: &b {a: 1}\nd:\n  <<: *b\n")
	value, err := doc.ToJS(nil)
	if err != nil {
		t.Fatal(err)
	}
	inner, _ := value.(*Object).Get("d")
	if !inner.(*Object).Has("<<") {
		t.Fatalf("merge key should stay a plain key")
	}
}

func TestMaxAliasCount(t *testing.T) {
	doc := parseWorkflow(t, "a: &a [x, x]\nb: *a\nc: *a\n")
	limit := 1
	if _, err := doc.ToJS(&ToJSOptions{MaxAliasCount: &limit}); err == nil {
		t.Fatalf("expected the alias limit to trigger")
	}
	zero := 0
	if _, err := doc.ToJS(&ToJSOptions{MaxAliasCount: &zero}); err == nil || err.Error() != "Alias resolution is disabled" {
		t.Fatalf("expected alias resolution to be disabled, got %v", err)
	}
}

func TestErrorCodesAndPositions(t *testing.T) {
	doc := ParseDocument("a: 1\na: 2\n", nil)
	if len(doc.Errors) != 1 || doc.Errors[0].Code != CodeDuplicateKey || doc.Errors[0].Pos != [2]int{5, 6} {
		t.Fatalf("errors = %+v", doc.Errors)
	}
	if !doc.Errors[0].HasLinePos || doc.Errors[0].LinePos[0].Line != 2 {
		t.Fatalf("pretty errors should carry line positions: %+v", doc.Errors[0])
	}
}

func TestVisitOrderAndControl(t *testing.T) {
	doc := parseWorkflow(t, "a: [1, 2]\nb: 3\n")
	var seen []string
	Visit(doc, func(key VisitKey, item Item, path []Item) VisitResult {
		if scalar := AsScalar(item); scalar != nil {
			seen = append(seen, jsString(scalar.Value))
			if scalar.Value == 2.0 {
				return VisitResult{Action: VisitBreak}
			}
		}
		return VisitResult{}
	})
	if len(seen) != 3 || seen[0] != "a" || seen[2] != "2" {
		t.Fatalf("seen = %v", seen)
	}
}

func TestEmptyStream(t *testing.T) {
	stream := ParseAllDocuments("# only a comment\n", nil)
	if !stream.Empty || stream.Comment != " only a comment" {
		t.Fatalf("stream = %+v", stream)
	}
}

func TestMergeTagByNameNeedsTheTest(t *testing.T) {
	options := NewOptions()
	options.PrettyErrors = false
	// yaml-1.1 has no known tags, so a `!!merge` value other than `<<` is unresolved (npm yaml warns)
	doc := ParseDocument("%YAML 1.1\n---\na: !!merge foo\n", options)
	if len(doc.Errors) != 0 || len(doc.Warnings) != 1 || doc.Warnings[0].Code != CodeTagResolveFailed ||
		doc.Warnings[0].Message != "Unresolved tag: tag:yaml.org,2002:merge" {
		t.Fatalf("errors = %+v, warnings = %+v", doc.Errors, doc.Warnings)
	}
	if value := AsMap(doc.Contents).Get("a", false); value != "foo" {
		t.Fatalf("value = %v", value)
	}
	options.Merge = true
	doc = ParseDocument("a: !!merge foo\n", options)
	if len(doc.Warnings) != 0 || !AsScalar(AsMap(doc.Contents).Get("a", true)).IsMergeKey {
		t.Fatalf("core schema should resolve the known merge tag: %+v", doc.Warnings)
	}
}

func TestGetInEmptyPath(t *testing.T) {
	doc := parseWorkflow(t, "a: 1\n")
	if got := GetIn(AsMap(doc.Contents), nil, false); got != nil {
		t.Fatalf("getIn([]) = %v", got)
	}
	if got := doc.GetIn(nil, true); got != doc.Contents {
		t.Fatalf("doc.getIn([]) = %v", got)
	}
}
