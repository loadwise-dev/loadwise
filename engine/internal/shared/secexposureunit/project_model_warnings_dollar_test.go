package secexposureunit

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
)

func TestResolvesInProjectHandlesDollarExports(t *testing.T) {
	const fileName = "/project/src/auth.ts"
	const code = "export function $guard() {}\nexport function check$() {}\nexport function $guardExtra() {}\n"
	opts := ast.SourceFileParseOptions{FileName: fileName, Path: tspath.ToPath(fileName, "/project", true)}
	sources := []*ast.SourceFile{parser.ParseSourceFile(opts, code, core.ScriptKindTS)}

	if !resolvesInProject("./src/auth", "$guard", "/project", sources) {
		t.Error("expected $guard to resolve")
	}
	if !resolvesInProject("./src/auth", "check$", "/project", sources) {
		t.Error("expected check$ to resolve")
	}
	if resolvesInProject("./src/auth", "$guar", "/project", sources) {
		t.Error("did not expect prefix $guar to match $guard")
	}
	if resolvesInProject("./src/auth", "guard", "/project", sources) {
		t.Error("did not expect guard to match $guard")
	}
	for _, malformed := range []string{"guard[", "(check", "che.k$", ".*"} {
		if resolvesInProject("./src/auth", malformed, "/project", sources) {
			t.Errorf("interpreted %q as a regular expression", malformed)
		}
	}
}
