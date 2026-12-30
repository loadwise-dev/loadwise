package template

import (
	"strings"
	"testing"
)

func TestDynamicCloserRecordsUnmatchedOpeners(t *testing.T) {
	const opener = "<{a}>"
	const depth = 1024
	body := strings.Repeat(opener, depth)
	text := body + "</{a}>"
	parser := newTemplateParser(templateRegion{text: text, end: len(text), dialect: DialectHTML}, nil, nil)
	if parser.matchingDynamicCloser(len(opener)) != -1 {
		t.Fatal("outer tag was not closed")
	}
	if len(parser.dynamicClosers) != depth || parser.matchingDynamicCloser(len(body)) != len(body) {
		t.Fatal("expected all unmatched tags and the balanced innermost tag to be cached")
	}
}

func TestDynamicCloserKeepsNestedAndSiblingPairsSeparate(t *testing.T) {
	const outer = "<{page}>"
	const inner = "<{title}>"
	const text = outer + inner + "Hello</{title}><{icon}/></{page}><{footer}></{footer}>"
	parser := newTemplateParser(templateRegion{text: text, end: len(text), dialect: DialectHTML}, nil, nil)
	if got := parser.matchingDynamicCloser(len(outer)); got != strings.Index(text, "</{page}>") {
		t.Fatalf("outer close at %d", got)
	}
	if got := parser.matchingDynamicCloser(len(outer + inner)); got != strings.Index(text, "</{title}>") {
		t.Fatalf("cached inner close at %d", got)
	}
	footer := strings.Index(text, "<{footer}>") + len("<{footer}>")
	if got := parser.matchingDynamicCloser(footer); got != footer {
		t.Fatalf("sibling close at %d", got)
	}
}

func TestMismatchedCloserDoesNotLeakSnippetDepth(t *testing.T) {
	tracker := newSvelteScopeTracker()
	tracker.trackConditional("#snippet title()")
	tracker.trackConditional("#if show")
	tracker.trackConditional("/if")
	if !tracker.snippetBlockOpen() {
		t.Fatal("closing a nested conditional closed its enclosing snippet")
	}
	tracker.trackConditional("/each")
	if tracker.conditionalBlockOpen() || tracker.snippetBlockOpen() {
		t.Fatal("snippet survived the last block")
	}
}

func TestWrittenValueSpansLinesAndSkipsExpressionTrivia(t *testing.T) {
	attribute := &MarkupAttribute{Line: 1, Column: 1}
	for source, want := range map[string]string{
		"class=\"one\ntwo\" title='x'": "one\ntwo",
		"class={/* } */ name}":         "/* } */ name",
		"class={name // }\n}":          "name // }\n",
		"class={`a${`}`}`}":            "`a${`}`}`",
		"class={unfinished":            "",
		"class=\"unfinished":           "",
	} {
		if got := WrittenValue(&MarkupDocument{Text: source}, attribute); got != want {
			t.Errorf("%q: got %q, want %q", source, got, want)
		}
	}
}
