package analysismodule

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func TestExportsThatAHostUses(t *testing.T) {
	const query = "import gql from 'tag'\nexport const FIND = gql`query { order { id } }`\n"
	generator := map[string]string{".graphql_code_generator.js": "module.exports = {}"}
	previews := map[string]string{"package.json": `{"scripts":{"dev":"email dev --dir mails/templates"}}`}
	testRunner := map[string]string{"package.json": `{"scripts":{"test":"vitest run --dir mails/templates","lint":"next lint --dir mails/templates"}}`}
	exported := map[string]string{"package.json": `{"scripts":{"build":"cd web && npx email export --outDir out --dir=mails/templates"}}`}
	afterEmail := map[string]string{"package.json": `{"scripts":{"check":"email dev && vitest --dir mails/templates"}}`}
	pages := map[string]string{"package.json": `{"scripts":{"dev":"serve --pages-dir ./mails/templates"}}`}
	for name, example := range map[string]struct {
		file, text, export string
		line               int
		others             map[string]string
		reason             string
	}{
		"interop":                  {"pool.js", "export { pool as 'module.exports' }", "module.exports", 1, nil, interopReason},
		"shared local helper":      {"bill.cjs", "function fee() {}\nfunction total() { return fee() }\nmodule.exports = { fee, total }", "fee", 3, nil, localHelperReason},
		"shadowed helper":          {"bill.cjs", "function fee() {}\nfunction total(fee) { return fee() }\nmodule.exports = { fee, total }", "fee", 3, nil, ""},
		"recursive helper":         {"bill.cjs", "function fee() { return fee() }\nfunction total() {}\nmodule.exports = { fee, total }", "fee", 3, nil, ""},
		"other export value":       {"bill.cjs", "function fee() {}\nfunction total() { return fee() }\nmodule.exports = { fee: extra, total }", "fee", 3, nil, ""},
		"property with same name":  {"bill.cjs", "function fee() {}\nfunction total() { return tax.fee() }\nmodule.exports = { fee, total }", "fee", 3, nil, ""},
		"test data":                {"hash/testdata/hash.js", "export const toHex = 1", "toHex", 1, nil, testDataReason},
		"told to skip":             {"types.ts", "// ts-unused-exports:disable-next-line\nexport type Row = 1", "Row", 2, nil, keptExportReason},
		"public tag":               {"types.ts", "/**\n * A row.\n * @public\n */\nexport type Row = 1", "Row", 5, nil, keptExportReason},
		"comment of another":       {"types.ts", "// @public\nexport type Cell = 1\nexport type Row = 1", "Row", 3, nil, ""},
		"unnamed default":          {"scenarios/default.js", "export const one = 1\nexport default function (server) {}", "default", 2, nil, unnamedDefaultReason},
		"named default":            {"card.js", "export function Card() {}\nexport default Card", "default", 2, nil, ""},
		"grouped default":          {"mutations.js", "export const A = 1\nexport default { A }", "default", 2, nil, ""},
		"previewed folder":         {"mails/templates/hello.tsx", "export const Hello = 1\nexport default Hello", "default", 2, previews, folderCommandReason},
		"name in previewed folder": {"mails/templates/hello.tsx", "export const Hello = 1\nexport default Hello", "Hello", 1, previews, ""},
		"exported folder":          {"mails/templates/hello.tsx", "export const Hello = 1\nexport default Hello", "default", 2, exported, folderCommandReason},
		"folder of pages":          {"mails/templates/hello.tsx", "export const Hello = 1\nexport default Hello", "default", 2, pages, folderCommandReason},
		"folder of a test runner":  {"mails/templates/hello.tsx", "export const Hello = 1\nexport default Hello", "default", 2, testRunner, ""},
		"tool after the previews":  {"mails/templates/hello.tsx", "export const Hello = 1\nexport default Hello", "default", 2, afterEmail, ""},
		"other folder":             {"mails/lib/hello.tsx", "export const Hello = 1\nexport default Hello", "default", 2, previews, ""},
		"generated from":           {"orders.ts", query, "FIND", 2, generator, documentExportReason},
		"no generator":             {"orders.ts", query, "FIND", 2, nil, ""},
		"type assertion":           {"actions.ts", "type Assert<T extends never> = T\nexport type Checked = Assert<Exclude<Keys, Known>>", "Checked", 2, nil, typeAssertionReason},
		"type of a generic":        {"actions.ts", "type Box<T extends never> = T\nexport type Checked = Other<Keys>", "Checked", 2, nil, ""},
		"assertion with two":       {"actions.ts", "type Pick<T extends never, U> = T\nexport type Checked = Pick<Keys, Known>", "Checked", 2, nil, ""},
		"document call":            {"orders.ts", "import gql from 'tag'\nexport const FIND = gql(`query { order { id } }`)\n", "FIND", 2, generator, documentExportReason},
		"beside a document":        {"orders.ts", query + "export const total = 1", "total", 3, generator, ""},
	} {
		onDisk, inventory := map[string]string{"/repo/" + example.file: example.text}, []string{example.file}
		for file, text := range example.others {
			onDisk["/repo/"+file] = text
			inventory = append(inventory, file)
		}
		finding := rule.NewFinding(example.file, example.line, 1, "unused-export", "message")
		finding.Set("exportName", example.export)
		explainHostExports(scannedProject{root: "/repo", fileSystem: vfstest.FromMap(onDisk, true)}, inventory, []*rule.Finding{finding})
		if got := finding.String("contextualReason"); got != example.reason {
			t.Errorf("%s: reason = %q", name, got)
		}
	}
}
