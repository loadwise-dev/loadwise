package analysismodule

import "testing"

func TestFilesThatStartThemselves(t *testing.T) {
	expectReasons(t, map[string]string{
		"src/entry.tsx":          "import { mount } from './mount'\nmount(document.body)\n",
		"src/setup.ts":           "import 'fake-timers/auto'\n",
		"src/globals.ts":         "interface OrderRow { id: string }\n",
		"public/menu.js":         "function openMenu() {}\n",
		"src/api/find-order.ts":  "import gql from 'tag'\nconst FIND = gql`query { order { id } }`\n",
		"src/never-called.ts":    "import { rows } from './rows'\nconst total = () => rows.length\n",
		"src/legacy.js":          "const rows = require('./rows')\nfunction total() { return rows.length }\n",
		"src/empty.ts":           "// import { rows } from './rows'\n",
		"old/common.js":          "start()\nexports.stop = () => {}\n",
		"amd/rows.js":            "define(['rows'], (rows) => rows)\n",
		"server/jobs/nightly.js": "require('../queue').start()\n",
		"web/jobs/nightly.js":    "require('../queue').start()\n",
		"server/index.js":        "require('./jobs/nightly')\n",
		"esm/rows.mjs":           "export const rows = []\nstart()\n",
		"edge/redirect.js":       "import cf from 'edge'\nconst store = cf.kvs()\nasync function handler(event) { return store }\n",
		"old/api.js":             "/**\n * Platform function entry point.\n */\nexport default { fetch }\n",
		"src/rows.ts":            "// Kept for the partner build, which imports this path.\nexport const rows = []\n",
		"src/refund.ts":          "/**\n * Runs inside a transaction, so it must not call other services.\n */\nexport const refund = 1\n",
		"src/billing.ts":         "// Entry point for the billing module.\nexport const billing = 1\n",
		"src/directive.ts":       "'use server'\n",
		"config/site.example.ts": "export const title = 'Shop'\n",
		"server/api/latest.ts":   "export default defineEventHandler(() => 1)\n",
		"src/plugins/errors.ts":  "import { defineNuxtPlugin } from '#imports'\nexport default defineNuxtPlugin(() => ({}))\n",
		"src/plugins/names.ts":   "export default ['errors']\n",
		"lib/api/latest.ts":      "export default defineEventHandler(() => 1)\n",
		"src/parse.ts":           "export async function parse() {}\nvoid parse().catch(report)\n",
		"src/label.ts":           "export function Label() {}\nLabel.width = 4\nregister()\n",
		"src/names.ts":           "// Kept for backwards compatibility.\nexport const names = []\n",
		"src/entry-points.ts":    "export const title = 'entry point'\n",
	}, map[string]string{
		"src/entry.tsx": startsItselfReason, "src/setup.ts": startsItselfReason, "src/globals.ts": startsItselfReason,
		"public/menu.js": startsItselfReason, "src/api/find-order.ts": startsItselfReason,
		"src/never-called.ts": "", "src/legacy.js": "", "src/empty.ts": "", "old/common.js": "", "amd/rows.js": "",
		"edge/redirect.js": startsItselfReason, "old/api.js": commentReason, "src/rows.ts": commentReason,
		"src/refund.ts": "", "src/billing.ts": "",
		"src/directive.ts": "", "config/site.example.ts": exampleReason, "server/api/latest.ts": nitroReason, "lib/api/latest.ts": "", "src/plugins/errors.ts": nitroReason, "src/plugins/names.ts": "",
		"src/parse.ts": runsItselfReason, "src/label.ts": "", "src/names.ts": "", "src/entry-points.ts": "",
		// The server uses its copy, so this one is a leftover.
		"web/jobs/nightly.js": "", "esm/rows.mjs": "",
	})
}

func TestFilesLoadedByTheirPlace(t *testing.T) {
	const handler = "export default (request) => request.id\n"
	texts, want := map[string]string{}, map[string]string{}
	add := func(file, text, reason string) { texts[file], want[file] = text, reason }
	for _, name := range []string{"create", "read", "update", "remove", "list"} {
		add("lambda/"+name+".js", handler, samePlaceReason)
		add("charts/"+name+"/metadata.ts", handler, samePlaceReason)
		add("api/"+name+"/services/"+name+"-service.ts", handler, samePlaceReason)
		add("legacy/validators/"+name+".ts", handler, "")
		add("kit/"+name+".tsx", "export const Part = () => <hr/>\n", "")
		add("lessons/"+name+"/checks.ts", "import { Row } from './row'\nconst total = 1\ntype Check = Row<typeof total>\n", samePlaceReason)
		add("types/"+name+".ts", "export interface Row { id: string }\n", "")
		add("fields/"+name+"/index.ts", "export * from './Field'\n", "")
		add("lib/"+name+".js", handler, "")
		add("agents/"+name+".js", "export const "+name+"Agent = { run: () => 1 }\n", "")
		add("plugins/"+name+"-rows.js", "export const hook_"+name+" = () => 1\n", samePlaceReason)
		add("hooks/"+name+".js", "exports.handler = () => 1\n", samePlaceReason)
	}
	// Two of seven are in use, so the rest say nothing about each other.
	texts["lib/format.js"], texts["lib/parse.js"] = handler, handler
	texts["lambda/create.test.js"] = "test('creates', () => {})\n"
	add("few/one.js", handler, "")
	add("few/two.js", handler, "")
	expectReasons(t, texts, want)
}

func TestDocumentsThatAGeneratorReads(t *testing.T) {
	const query = "import gql from 'tag'\nexport const FIND = gql`query { order { id } }`\n"
	const component = "import gql from 'tag'\nexport const Order = () => <hr/>\nconst FIND = gql`query { order { id } }`\n"
	expectReasons(t, map[string]string{"src/order.query.ts": query, "src/order.tsx": component, "codegen-main.ts": "export default {}\n"},
		map[string]string{"src/order.query.ts": documentReason, "src/order.tsx": ""})
	expectReasons(t, map[string]string{
		"src/call.ts":     "import { gql } from 'client';\nexport default gql(`query Order { order { id } }`);\n",
		"src/fragment.ts": "import { gql } from 'client';\nconst Part = gql(`fragment Part on User { id }`);\nexport default Part;\n",
		"src/made.ts":     "import { make } from 'client';\nexport default make(`query Order { order { id } }`);\n", "codegen.ts": "export default {}\n",
	}, map[string]string{"src/call.ts": documentReason, "src/fragment.ts": documentReason, "src/made.ts": ""})
	expectReasons(t, map[string]string{"src/order.query.ts": query}, map[string]string{"src/order.query.ts": ""})
}

func TestTestNamedLikeItsSubjectIsNoCopy(t *testing.T) {
	const subject = "const { rows } = require('./rows')\n"
	expectReasons(t, map[string]string{
		"src/jobs/nightly.js":  "exports.nightly = 1\n",
		"src/main.js":          "require('./jobs/nightly')\n",
		"unit/jobs/nightly.js": subject + "describe('nightly', () => {})\n",
		"web/jobs/nightly.js":  subject + "start(rows)\n",
	}, map[string]string{"unit/jobs/nightly.js": startsItselfReason, "web/jobs/nightly.js": ""})
}
