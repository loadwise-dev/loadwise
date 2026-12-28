package polyglot

import (
	"os"
	"path/filepath"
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

func TestPHPStaticClassNamesThatLookLikeExponents(t *testing.T) {
	const body = "e123::run(); $result = E7::next(); useClass(e42\\Model\\Item::class);"
	const controls = "echo 1e123; $e123::run(); \\e123::run(); Name123::run(); 'e123::'; /* e123:: */ // e123::\n" +
		"namespace e123\\Model; use e123\\Model\\Item;\n" +
		"echo <<<TEXT\ne123::\nTEXT;\n"
	source := "<?php\n" + body + "\n" + controls
	want := "     \n_123::run(); $result = _7::next(); useClass(_42\\Model\\Item::class);\n" + controls
	if got := string(maskPhpTemplate([]byte(source))); got != want {
		t.Errorf("got %q, want %q", got, want)
	}
	if maskPhpTemplate([]byte("<?php\n"+controls)) != nil {
		t.Error("a file without exponent-shaped static class names needs no rewrite")
	}
}

func TestPHPStaticCallRetryKeepsOriginalFindingsAndErrors(t *testing.T) {
	root, err := filepath.Abs("../../../../..")
	if err != nil {
		t.Fatal(err)
	}
	parser := &scan{ctx: t.Context(), binary: resolveAstGrepBinary(root), config: ruleConfig(root, "sgconfig.yml")}
	if parser.binary == "" {
		t.Skip("ast-grep is not installed")
	}
	languageFor, err := (Request{}).languages()
	if err != nil {
		t.Fatal(err)
	}
	const inner = "if ($d) { e123::run(E7\\Model\\Item::class); }"
	const source = "<p>Example</p>\n<?php\nif ($a) { if ($b) { if ($c) { " + inner + " } } }"
	directory := t.TempDir()
	var jobs []compatRetryJob
	for file, text := range map[string]string{"valid.php": source, "broken.php": source + "\n$result = ;"} {
		filename := filepath.Join(directory, file)
		if err := os.WriteFile(filename, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		jobs = append(jobs, compatRetryJob{file: file, filename: filename, evidence: []*match{{RuleID: "syntax-error", Language: "Php"}}})
	}
	results := parser.retryCompatibilityBatch(languageFor("valid.php").Rules, jobs)
	valid := results["valid.php"]
	if valid.err != nil || len(valid.matches) != 1 || valid.matches[0].RuleID != "deep-control-flow" || valid.matches[0].Text != inner {
		t.Fatalf("expected the original innermost conditional, got %+v", valid)
	}
	if broken, found := results["broken.php"]; !found || broken.err != nil || broken.matches != nil {
		t.Fatalf("unexpected recovery of invalid PHP: %+v", broken)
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
			got := applyRewrites(test.language, []*match{&evidence}, []byte(test.source))
			if string(got) != test.want {
				t.Fatalf("got %q, want %q", got, test.want)
			}
		})
	}
}
