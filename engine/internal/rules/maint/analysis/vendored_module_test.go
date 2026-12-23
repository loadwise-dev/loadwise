package analysis

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func TestVendoredModuleNeedsMatchingOrigin(t *testing.T) {
	const folder = "/app/libs/textTools/"
	const license = "Copyright Fixture Authors. All rights reserved."
	const upstream = "Parts derived from https://github.com/example/utility repository:\n\n" + license
	const origin = "/* lint */\n'use strict';\n// Source: https://github.com/example/node-text-tools\n"
	const issue = "https://github.com/example/node-text-tools/issues/4"
	const export = "module.exports = function parse(a,b,c,d,e,f){return a};"
	const link = "// https://github.com/example/word-counter/blob/main/index.js\n"
	for _, sample := range []struct {
		name, header, entry, license string
		want                         bool
	}{
		{"main.js", "", origin, license, true},
		{"sub/util.js", "// See " + issue + "\n", "", license, true},
		{"sub/util.js", "/* See " + issue + " */\n", "", license, true},
		{"sub/util.js", "const link = '" + issue + "';\n", "", license, false},
		{"sub/util.js", "process.emitWarning('See " + issue + "');\n", "", license, false},
		{"sub/util.js", "const local = 1;\n// See " + issue + "\n", "", license, false},
		{"nested/helpers/util.js", "// Copyright Fixture Authors.\n", "", upstream, true},
		{"parse.js", "// Copyright Acme Inc.\n", "", "Copyright Acme Inc. All rights reserved.", false},
		{"main.js", "// Copyright Fixture Authors.\n", "", "Project homepage https://github.com/example/tool\n" + license, false},
		{"main.js", "// Copyright Fixture Authors.\n", "", license + "\nParts copied from https://github.com/example/utility\nCopyright Others.", false},
		{"one/two/three/util.js", "", origin, license, false},
		{"main.js", "", origin, "", false},
		{"main.js", "", "", license, false},
		{"main.js", "// Copyright Other Authors.\n", "", license, false},
		{"main.js", "", "// Source: https://github.com/example/other\n", license, false},
		{"main.js", "", "const demo = `" + origin + "`;", license, false},
		{"sub/util.js", "require('text-tools');", "", license, false},
		{"wordCounter.js", link, "", "", true},
		{"caller.js", link, "", "", false},
		{"wordCounter.js", link + "const custom = 1;\n", "", "", false},
	} {
		file := folder + sample.name
		source := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: file, Path: tspath.Path(file)}, sample.header+export, core.ScriptKindJS)
		files := vfstest.FromMap(map[string]string{folder + "index.js": sample.entry, folder + "LICENSE": sample.license}, true)
		style := rule.NewFinding(file, 1, 1, "long-parameter-list", "")
		other := rule.NewFinding(file, 1, 1, "unreachable-code", "")
		findings := []*rule.Finding{style, other}
		ContextualizeVendoredModule(files, source, "/app", "libs/textTools/"+sample.name, findings)
		if (findings[0].String("contextualReason") != "") != sample.want || findings[1] != other || style.String("contextualReason") != "" {
			t.Errorf("%+v: got %q", sample, findings[0].String("contextualReason"))
		}
	}
}

func TestThirdPartyReadmeRequiresExplicitSourceAndFileList(t *testing.T) {
	const origin = "These files are from the [Engine](https://github.com/example/engine) repository:\r\n"
	const files = "- other.js\r\n- decoder.worker.js\r\n"
	for _, sample := range []struct {
		folder, readme string
		want           bool
	}{
		{"3rdparty", origin + files, true},
		{"third-party", origin + files, true},
		{"third_party", origin + files, true},
		{"3rd-party", origin + files, true},
		{"3rd_party", origin + files, true},
		{"thirdparty", origin + files, true},
		{"vendor", origin + files, true},
		{"src", origin + files, false},
		{"3rdparty", "These files are from our project:\n" + files, false},
		{"3rdparty", "See https://github.com/example/engine\n" + files, false},
		{"3rdparty", origin + "- other.js\n\nLocal adapters:\n" + files, false},
		{"3rdparty", origin + "- decoder.worker.jsx\n", false},
		{"3rdparty", origin + "- nested/decoder.worker.js\n", false},
	} {
		file := sample.folder + "/decoder.worker.js"
		fs := vfstest.FromMap(map[string]string{"/app/" + sample.folder + "/README.md": sample.readme}, true)
		for _, id := range []string{"unused-local-function", "unused-local-variable", "var-declaration", "unreachable-code"} {
			saved := rule.NewFinding(file, 1, 1, id, "")
			findings := []*rule.Finding{saved}
			ContextualizeVendoredModule(fs, parseSource("var local;"), "/app", file, findings)
			if (findings[0].String("contextualReason") != "") != (sample.want && id != "unreachable-code") || saved.String("contextualReason") != "" {
				t.Errorf("%s %s %q: unexpected contextualization", file, id, sample.readme)
			}
		}
	}
}

type redirectedMetadata struct{ vfs.FS }

func (redirectedMetadata) Realpath(name string) string    { return "/other" + name }
func (redirectedMetadata) ReadFile(string) (string, bool) { panic("read outside module") }

func TestVendoredModuleKeepsProjectBoundary(t *testing.T) {
	const file = "libs/widget/parse.js"
	source := parseSource("module.exports = parse;")
	fs := vfstest.FromMap(map[string]string{"/app/libs/widget/LICENSE": "Copyright Example", "/app/libs/widget/index.js": "// Source: https://github.com/example/widget"}, true)
	if copiedModule(redirectedMetadata{fs}, source, "/app", file) {
		t.Error("followed redirected metadata")
	}
	for _, outside := range []string{"../libs/widget/page.js", "/app/libs/widget/main.js", "C:/libs/widget/page.js", "libs/widget/../parse.js"} {
		if copiedModule(nil, source, "/app", outside) {
			t.Errorf("accepted %s", outside)
		}
	}
}

func TestOpenAPIFilesListIsExactAndNotCachedWithSource(t *testing.T) {
	const file = "pkg/models/A.ts"
	const listing = "/app/pkg/.openapi-generator/FILES"
	const text = "import {Thing} from './lib'; export class Generated {}"
	for _, test := range []struct {
		record string
		want   bool
	}{
		{"README.md\r\nmodels/A.ts\r\n", true},
		{"models/A.ts", true},
		{"models/A.tsx\n", false},
		{"manual/models/A.ts\n", false},
		{"../models/A.ts\n", false},
		{"", false},
	} {
		files := vfstest.FromMap(map[string]string{listing: test.record, "/app/.openapi-generator/FILES": "pkg2/models/A.ts"}, true)
		unused := rule.NewFinding(file, 1, 1, "unused-import", "")
		size := rule.NewFinding(file, 1, 1, "large-class", "")
		dead := rule.NewFinding(file, 1, 1, "unreachable-code", "")
		findings := []*rule.Finding{unused, size, dead}
		ContextualizeVendoredModule(files, parseSource(text), "/app", file, findings)
		if (findings[0].String("contextualReason") != "") != test.want || (findings[1].String("contextualReason") != "") != test.want ||
			(dead.String("contextualReason") != "" || unused.String("contextualReason") != "") {
			t.Errorf("record %q: want only generated imports and size contextual=%t", test.record, test.want)
		}
	}
}
