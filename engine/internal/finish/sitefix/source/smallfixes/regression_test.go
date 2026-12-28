package smallfixes

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
)

func parseSource(name string, text string) *ast.SourceFile {
	options := ast.SourceFileParseOptions{FileName: "/" + name, Path: tspath.Path("/" + name)}
	return parser.ParseSourceFile(options, text, core.GetScriptKindFromFileName(name))
}

func TestPreviousNumericUser(t *testing.T) {
	cases := []struct {
		name, text string
		line       int
		want       string
	}{
		{"earlier user", "FROM a\nUSER 1000\nRUN x\nUSER root\nCMD y", 4, "1000"},
		{"heredoc body is not an instruction", "FROM a\nRUN <<EOF\nUSER 1000\nEOF\nUSER root", 5, ""},
		{"tab-stripped heredoc", "FROM a\nUSER 1000\nRUN <<-'E F'\nUSER 2000\n\tE F\nUSER root", 6, "1000"},
		{"heredoc body after the root user", "FROM a\nUSER 1000\nUSER root\nCOPY <<EOF /x\ny\nEOF", 3, ""},
		{"escape directive", "# escape=`\nFROM a\nUSER 1000\nRUN dir C:\\\nUSER root", 5, "1000"},
		{"comment inside a continuation", "FROM a\nUSER 1000\nRUN a \\\n# note\n\n b\nUSER root", 7, "1000"},
		{"escaped escape does not continue", "FROM a\nUSER 1000\nRUN a \\\\\nUSER root", 4, "1000"},
		{"crlf", "FROM a\r\nUSER 1000\r\nUSER root\r\n", 3, "1000"},
	}
	for _, each := range cases {
		t.Run(each.name, func(t *testing.T) {
			if got := previousNumericUser(each.text, each.line); got != each.want {
				t.Fatalf("got %q, want %q", got, each.want)
			}
		})
	}
}

func writeFile(t *testing.T, text string, parts ...string) {
	t.Helper()
	file := filepath.Join(parts...)
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestNativeBcryptLookup(t *testing.T) {
	const declares = `{"dependencies":{"bcrypt":"^5"}}`
	nested := func(root string) string { return filepath.Join(root, "app", "src", "a.ts") }

	root := t.TempDir()
	writeFile(t, "{ not json", root, "app", "package.json")
	writeFile(t, "\uFEFF"+declares, root, "package.json")
	if !declaresNativeBcrypt(nested(root)) {
		t.Error("an unreadable package.json must not hide the parent manifest, nor a byte order mark its content")
	}

	root = t.TempDir()
	writeFile(t, "{}", root, "app", "package.json")
	writeFile(t, declares, root, "package.json")
	if declaresNativeBcrypt(nested(root)) {
		t.Error("the nearest manifest decides")
	}
	if resolvesNativeBcrypt(nested(root)) {
		t.Error("bcrypt is not installed")
	}
	writeFile(t, "{}", root, "node_modules", "bcrypt", "package.json")
	if !resolvesNativeBcrypt(nested(root)) {
		t.Error("an installed bcrypt resolves from a parent folder")
	}
}

func TestUploadLimitDeclaration(t *testing.T) {
	if got := limitDeclarationFor(1e21); got != "const MAX_UPLOAD_FILE_SIZE_BYTES = 1e+21;" {
		t.Errorf("got %q", got)
	}
	text := "/** @typedef {string} Name */\nimport multer from 'multer';\nmulter();"
	edit, ok := limitDeclarationEdit(parseSource("a.js", text), text, "D")
	if want := len(text) - len("\nmulter();"); !ok || edit.Start != want {
		t.Errorf("got %+v %v, want an edit at %d", edit, ok, want)
	}
}

func TestOutputBudgetMustBeASafeInteger(t *testing.T) {
	finding := jsv.NewObject()
	finding.Set("outputCapKey", "max_output_tokens")
	finding.Set("configuredOutputBudget", float64(1<<53))
	if _, _, ok := previewOutputBudget(sitefix.Input{Finding: finding}); ok {
		t.Error("an unsafe integer must give no fix")
	}
	finding.Set("configuredOutputBudget", 4096.0)
	if budget, _, ok := previewOutputBudget(sitefix.Input{Finding: finding}); !ok || budget != 4096 {
		t.Errorf("got %d %v", budget, ok)
	}
}
