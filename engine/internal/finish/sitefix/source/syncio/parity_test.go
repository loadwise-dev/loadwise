package syncio

import (
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source/sourcetest"
	"strconv"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source/fixkit"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func TestImportPlanIsBuiltOncePerFile(t *testing.T) {
	text := "import { readFileSync } from 'fs';\nexport async function a(p) { return readFileSync(p); }\nexport async function b(p) { return readFileSync(p); }\n"
	file := sitefix.NewFile("a.ts", "/a.ts", text, nil)
	plans := &importPlans{}
	first := plans.of(file.Source)
	if first.siteCount != 2 || first.importEdit == nil {
		t.Fatalf("plan: %+v", first)
	}
	if plans.of(file.Source) != first {
		t.Error("the plan of a file was built twice")
	}
}

func TestHashInAMapCallbackWithAJSDocReturnType(t *testing.T) {
	text := "import bcrypt from 'bcrypt';\nexport async function run(list) {\n  return list.map(\n    /** @returns {string} */\n    (p) => bcrypt.hashSync(p, 10),\n  );\n}\n"
	fix := sourcetest.NewProject(t, Builders(), map[string]string{"a.js": text}).Build(t, "password-hash-sync-in-async", "a.js", "bcrypt.hashSync")
	wantText(t, text, fix, "import bcrypt from 'bcrypt';\nexport async function run(list) {\n  return await Promise.all(list.map(\n    /** @returns {string} */\n    async (p) => await bcrypt.hash(p, 10),\n  ));\n}\n")
}

func TestNewImportGoesAfterAByteOrderMarkAndShebang(t *testing.T) {
	for _, preamble := range []string{"", "\uFEFF", "#!/usr/bin/env node\n", "\uFEFF#!/usr/bin/env node\r\n"} {
		text := preamble + "run();\n"
		file := sitefix.NewFile("a.ts", "/a.ts", text, nil)
		edit := fixkit.NewImportInsertion(text, file.Source, nil, []string{"import x from 'x';"})
		if edit.Start != len(preamble) {
			t.Errorf("%q: inserted at %d, want %d", preamble, edit.Start, len(preamble))
		}
	}
}

func BenchmarkSyncFixesOfOneFile(b *testing.B) {
	var text strings.Builder
	text.WriteString("import { readFileSync } from 'fs';\n")
	const sites = 200
	for index := range sites {
		text.WriteString("export async function f" + strconv.Itoa(index) + "(p) { return readFileSync(p); }\n")
	}
	file := sitefix.NewFile("a.ts", "/a.ts", text.String(), nil)
	for b.Loop() {
		builder := Builders()["node-sync-fs-in-async"]
		position := 0
		for range sites {
			position += strings.Index(file.Text[position:], "return readFileSync") + len("return ")
			builder(sitefix.Input{Node: sitefix.NodeAt(file, position), File: file, Offset: position})
		}
	}
}

func TestAddedRequiresKeepTheCommentOfTheStatementTheyFollow(t *testing.T) {
	text := "const express = require('express'); // eslint-disable-line\nconst app = express();\n"
	source := sitefix.NewFile("a.js", "/a.js", text, nil).Source
	statements := tsx.Statements(source.AsNode())
	at := strings.Index(text, "\n")
	compression := compressionImportEdit(source, text, "compression", "\n", statements[1])
	if compression.Start != at || compression.NewText != "\nconst compression = require('compression');" {
		t.Errorf("compression: %+v", compression)
	}
	if added := linesAfter(text, statements[0], source, []string{"added();"}); added.Start != at || added.End != at {
		t.Errorf("lines after: %+v", added)
	}
}
