package parser

import (
	"strings"
	"testing"

	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/internal/core"
	"github.com/microsoft/typescript-go/internal/diagnostics"
)

func TestLoadwiseInvalidFileNamePropagates(t *testing.T) {
	for _, name := range []string{"relative.ts", "/folder/../example.ts"} {
		t.Run(name, func(t *testing.T) {
			defer func() {
				message, _ := recover().(string)
				if !strings.Contains(message, "fileName should be normalized and absolute") {
					t.Fatalf("expected the original file name error, got %q", message)
				}
			}()
			ParseSourceFile(ast.SourceFileParseOptions{FileName: name}, "", core.ScriptKindTS)
		})
	}
}

func TestLoadwiseParserFailureDiagnostic(t *testing.T) {
	var file *ast.SourceFile
	func() {
		defer recoverParse(&file, ast.SourceFileParseOptions{FileName: "/valid.ts"}, core.ScriptKindTS)
		panic("unexpected parser failure")
	}()
	if issues := file.Diagnostics(); len(issues) != 1 || issues[0].Code() != diagnostics.LoadwiseParserFailed.Code() {
		t.Fatalf("expected a parser failure diagnostic, got %v", issues)
	}
}

func TestLoadwiseNestingRecovery(t *testing.T) {
	for _, sample := range []struct {
		name, open, close, normal string
		kind                      core.ScriptKind
	}{
		{"blocks.ts", "{", "}", "const value = 1;", core.ScriptKindTS},
		{"arrays.json", "[", "]", "[1]", core.ScriptKindJSON},
		{"objects.json", `{"item":`, "}", `{"item":1}`, core.ScriptKindJSON},
	} {
		t.Run(sample.name, func(t *testing.T) {
			opts := ast.SourceFileParseOptions{FileName: "/" + sample.name, Path: "/nested"}
			deep := strings.Repeat(sample.open, MaxNesting+1) + "1" + strings.Repeat(sample.close, MaxNesting+1)
			checkRefusal := func(file *ast.SourceFile) {
				t.Helper()
				if issues := file.Diagnostics(); len(issues) != 1 || issues[0].Code() != diagnostics.LoadwiseNestingTooDeep.Code() {
					t.Fatalf("expected nesting refusal, got %v", issues)
				}
			}

			// Inspect the unwind before putParser clears the state. Bypass
			// bounded so the test also exercises the recursive JSON paths.
			parser := newParser()
			parser.initializeState(opts, deep, sample.kind)
			parser.nextToken()
			var file *ast.SourceFile
			func() {
				defer recoverParse(&file, opts, sample.kind)
				if sample.kind == core.ScriptKindJSON {
					file = parser.parseJSONText()
				} else {
					file = parser.parseSourceFileWorker()
				}
			}()
			checkRefusal(file)
			if parser.nesting != 0 {
				t.Errorf("nesting after unwind = %d, want 0", parser.nesting)
			}

			for range 3 {
				checkRefusal(ParseSourceFile(opts, deep, sample.kind))
				normal := ParseSourceFile(opts, sample.normal, sample.kind)
				if len(normal.Diagnostics()) != 0 || normal.Text() != sample.normal {
					t.Fatal("ordinary parse failed after nesting refusal")
				}
			}
		})
	}
}
