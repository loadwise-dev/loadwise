package syncio

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source/sourcetest"
)

func TestReadFixUsesTheImportedBinding(t *testing.T) {
	const syncImport = "import { readFileSync as readNow } from 'node:fs';\n"
	const asyncImport = "import { readFile } from 'node:fs/promises';\n"
	const imports = syncImport + asyncImport
	const read = "return readNow(file);"
	const normal = "async function load(file) { " + read + " }"
	const fixed = "async function load(file) { return await readFile(file); }"
	const sibling = "function other(readFile) { return readFile(); }\n"
	const ruleID = "node-sync-fs-in-async"
	sourcetest.RunSiteCases(t, ruleID, Builders()[ruleID], []sourcetest.SiteCase{
		{
			Name: "parameter shadows promise import", File: "load.ts", Target: "readNow(file)",
			Code: imports + "async function load(file, readFile) { " + read + " }",
		},
		{
			Name: "destructured local shadows promise import", File: "load.ts", Target: "readNow(file)",
			Code: imports + "async function load(file) { const { readFile } = io; " + read + " }",
		},
		{
			Name: "reuse promise import", File: "load.ts", Target: "readNow(file)",
			Code: imports + normal, Want: asyncImport + fixed,
		},
		{
			Name: "unrelated parameter", File: "load.ts", Target: "readNow(file)",
			Code: imports + sibling + normal, Want: asyncImport + sibling + fixed,
		},
	})
}
