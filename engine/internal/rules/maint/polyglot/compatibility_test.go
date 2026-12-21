package polyglot

import (
	"strings"
	"testing"
)

func TestMaskPhpTemplateKeepsOffsets(t *testing.T) {
	source := "<h1>\n<?php echo $a ?>\n<p><?= \"?>\" ?></p>\n<?php // c ?>\n"
	want := "    \n      echo $a ; \n       \"?>\" ;     \n           ; \n"
	if got := string(maskPhpTemplate([]byte(source))); got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
	if maskPhpTemplate([]byte("<?php\necho 1;\n")) != nil {
		t.Fatal("a file without inline text needs no mask")
	}
}

func TestApplyRewrites(t *testing.T) {
	cases := []struct {
		name, language, source, want string
		evidence                     match
	}{
		{
			name: "go new expression", language: "Go", source: "x := new(1 + 2)",
			want:     "x := ne_(1 + 2)",
			evidence: match{RuleID: goNewCandidateID, Text: "new"},
		},
		{
			name: "go new type", language: "Go", source: "x := new([]byte)",
			evidence: match{RuleID: goNewCandidateID, Text: "new"},
		},
		{
			name: "java annotated varargs", language: "Java", source: "String @Nullable ... args",
			want:     "String           ... args",
			evidence: match{RuleID: "syntax-error", Text: "String @Nullable ... args"},
		},
		{
			name: "csharp conditional assignment", language: "CSharp", source: "a?.b = 1;",
			want:     "a .b = 1;",
			evidence: match{RuleID: csharpCandidateID, Text: "a?.b"},
		},
		{
			name: "csharp comparison", language: "CSharp", source: "a?.b == 1;",
			evidence: match{RuleID: csharpCandidateID, Text: "a?.b"},
		},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			evidence := test.evidence
			start := strings.Index(test.source, evidence.Text)
			evidence.Range.Start = &position{Column: start}
			evidence.Range.ByteOffset.Start, evidence.Range.ByteOffset.End = start, start+len(evidence.Text)
			got, err := applyRewrites(test.language, []*match{&evidence}, []byte(test.source))
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != test.want {
				t.Fatalf("got %q, want %q", got, test.want)
			}
		})
	}
}
