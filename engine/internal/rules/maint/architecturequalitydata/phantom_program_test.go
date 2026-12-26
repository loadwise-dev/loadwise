package architecturequalitydata

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
)

func TestPhantomProgramsUseTheirOwnModules(t *testing.T) {
	const call = "const fs = require('fs');\nif (fs.exists(path)) fs.remove(path);\n"
	for text, hidden := range map[string]bool{
		"const page = require('webpage').create();\n" + call:        true,
		"const casper = require(\"casper\").create();\n" + call:     true,
		call + "phantom.exit(0);\n":                                 true,
		call:                                                        false,
		call + "// runs under phantom\nrequire('webpage-tools');\n": false,
	} {
		source := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/p/script.js", Path: "/p/script.js"}, text, core.ScriptKindJS)
		found := CheckDeprecatedApis(source, "script.js")
		if len(found) != 1 || (found[0].String("contextualReason") != "") != hidden {
			t.Errorf("%q: %d findings, hidden %v", text, len(found), !hidden)
		}
	}
}
