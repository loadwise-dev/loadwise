package architecturequalitydata

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
)

func TestBrowserURLParsing(t *testing.T) {
	const ui = "import { useState } from 'react'; "
	const bare = "import links from 'url'; "
	const location = "const current = read(window.location.search); "
	const parse = "return links.parse(path);"
	for _, test := range []struct {
		name, imports, body string
		contextual          bool
	}{
		{"browser bundle", ui + bare, location + parse, true},
		{"client module", "'use client'; import * as links from 'url';", "const here = window.location;" + parse, true},
		{"node prefix", ui + "import links from 'node:url';", location + parse, false},
		{"require", ui + "const links = require('url');", location + parse, false},
		{"mixed imports", ui + bare + "import fs from 'node:fs';", location + parse, false},
		{"server helper", bare, location + parse, false},
		{"shared helper", ui + bare + "function other() {" + location + "}", parse, false},
		{"nested callback", ui + bare, "onClick(() => {" + location + "});" + parse, false},
		{"conditional read", ui + bare, "const here = isBrowser && window.location;" + parse, false},
		{"optional argument", ui + bare, "const here = ui?.read(window.location);" + parse, false},
		{"optional read", ui + bare, "const here = window?.location.search;" + parse, false},
		{"window alias", ui + bare, "const window = mock();" + location + parse, false},
		{"comment", ui + bare, "/* window.location */" + parse, false},
		{"later read", ui + bare, "if (path) " + parse + location, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			text := test.imports + "function navigate(path) {" + test.body + "}"
			source := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/p/a.ts", Path: tspath.Path("/p/a.ts")}, text, core.ScriptKindTS)
			findings := CheckDeprecatedApis(source, "a.ts")
			if len(findings) != 1 || findings[0].RuleID() != "deprecated-node-api" {
				t.Fatalf("expected one deprecation finding, got %d", len(findings))
			}
			if got := findings[0].String("contextualReason") != ""; got != test.contextual {
				t.Fatalf("contextual = %t, want %t", got, test.contextual)
			}
		})
	}
}
