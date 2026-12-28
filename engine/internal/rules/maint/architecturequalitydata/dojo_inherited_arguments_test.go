package architecturequalitydata

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
)

func TestDojoSuperclassCallsNeedArguments(t *testing.T) {
	const amd = "define(['dojo/_base/declare'], function (declare) { return declare(null, { build: function () { BODY } }); });"
	const global = "dojo.declare('app.Widget', null, { build: function () { BODY } });"
	const imported = "import declare from 'dojo/_base/declare'; export default declare(null, { build() { BODY } });"
	const unproven = "define(['app/declare'], function (declare) { return declare(null, { build: function () { BODY } }); });"
	for _, sample := range []struct {
		module, body string
		contextual   bool
	}{
		{amd, "this.inherited(arguments);", true},
		{amd, "this.inherited(arguments, [1]); log(arguments.length);", true},
		{global, "this.inherited(arguments);", true},
		{imported, "this.inherited(arguments);", true},
		{unproven, "this.inherited(arguments);", false},
		{amd, "this.inherited('build', arguments);", true},
		{amd, "this.inherited(build, arguments);", false},
		{amd, "this.inherited(args, [arguments[0]]);", false},
		{amd, "this.other(arguments); log(arguments[0]);", false},
		{amd, "list.inherited(arguments); log(arguments[0]);", false},
		{amd, "this.inherited(function () { return arguments[0]; }); log(arguments[0]);", false},
	} {
		text := "export {};\n" + replaceBody(sample.module, sample.body)
		source := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/p/a.ts", Path: tspath.Path("/p/a.ts")}, text, core.ScriptKindTS)
		reasons := []string{}
		for _, finding := range checkModernSyntax(source, "a.ts", nil) {
			// The nested function of the last case is a finding of its own.
			if finding.RuleID() == "arguments-object" {
				reasons = append(reasons, finding.String("contextualReason"))
			}
		}
		if len(reasons) == 0 || (reasons[0] == dojoSuperclassReason) != sample.contextual {
			t.Errorf("%q: reasons = %q, want contextual = %v", text, reasons, sample.contextual)
		}
	}
}

func replaceBody(module, body string) string {
	return strings.Replace(module, "BODY", body, 1)
}
