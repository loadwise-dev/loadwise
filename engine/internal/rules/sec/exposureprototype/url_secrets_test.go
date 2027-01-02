package exposureprototype

import (
	"strings"
	"testing"
	"time"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
)

func urlHasCredential(expression string) bool {
	options := ast.SourceFileParseOptions{FileName: "/p/a.ts", Path: "/p/a.ts"}
	file := parser.ParseSourceFile(options, expression, core.ScriptKindTS)
	return len(credentialsInUrl(file.Statements.Nodes[0].Expression())) > 0
}

func TestCredentialInUrl(t *testing.T) {
	for expression, want := range map[string]bool{
		"`${base}?token=${value}`":        true,
		"'/a?x=' + x + '&token=' + token": true,
		"'/a?to' + 'ken=' + value":        true,
		"`/a?token${part}=${value}`":      false,
		"`/a?${name}token=${value}`":      false,
		"`/a?token=${'fixed'}`":           false,
		"`/a?page=${page}`":               false,
	} {
		if got := urlHasCredential(expression); got != want {
			t.Errorf("%s: got %v, want %v", expression, got, want)
		}
	}
}

// Every value searched all the text before it again.
func TestLongUrlTemplateIsReadOnce(t *testing.T) {
	start := time.Now()
	urlHasCredential("`" + strings.Repeat("&page=${page}", 20_000) + "`")
	if elapsed := time.Since(start); elapsed > 3*time.Second {
		t.Errorf("took %v", elapsed)
	}
}
