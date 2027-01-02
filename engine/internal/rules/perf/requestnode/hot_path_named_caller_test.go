package requestnode

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/evidence"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
)

func TestUnicodeRequestCaller(t *testing.T) {
	const asset = `import fs from "node:fs";
		export async function lireÉtat() { return fs.readFileSync("logo.png"); }`
	for _, sample := range []struct{ name, route, want string }{
		{"named import", "export async function handler(req, res) { return await lireÉtat(); }", evidence.PerRequestFileContent},
		{"wrapped", "export async function handler(req, res) { return await (lireÉtat /* source */)(); }", evidence.PerRequestFileContent},
		{"shadowed", "export async function handler(req, res) { const lireÉtat = async () => 1; return await lireÉtat(); }", ""},
		{"suffix", "export async function handler(req, res) { const tat = async () => 1; return await tat(); }", ""},
		{"text", "export async function handler(req, res) { return 'lireÉtat()'; }", ""},
	} {
		t.Run(sample.name, func(t *testing.T) {
			checkPerRequestProgram(t, map[string]string{
				"assets.ts": asset,
				"boot.ts":   `import { lireÉtat } from "./assets"; export async function boot() { return await lireÉtat(); }`,
				"routes.ts": `import { lireÉtat } from "./assets"; ` + sample.route,
			}, "assets.ts", []string{sample.want})
		})
	}
}

func TestCommentedAliasesPreventShortCallerProof(t *testing.T) {
	const service = "export function load(rows: number[]) {}"
	for _, sample := range []struct {
		name, source string
		complete     bool
	}{
		{"block", `import {load /* note */ as run} from "./service"; run(rows);`, false},
		{"line", "import {load// note\u2028as run} from './service'; run(rows);", false},
		{"reexport", `export {load/**/as run} from "./service";`, false},
		{"long", "import {load" + strings.Repeat(" ", 512) + "/* hi */as run} from './service';", false},
		{"literal", `const label = "import {load /* note */ as run}";`, true},
		{"comment", "// load /* note */ as run", true},
		{"unrelated", `import {save /* note */ as run} from "./other"; run(rows);`, true},
		{"unchanged name", `import {load /* note */ as load} from "./service";`, true},
	} {
		t.Run(sample.name, func(t *testing.T) {
			project := testprogram.New(t, map[string]string{
				"service.ts": service,
				"boot.ts":    `import {load} from "./service"; load([1]);`,
				"routes.ts":  sample.source,
			})
			source := project.File(t, "service.ts")
			context := rule.NewContext(project.Engine.Scan, project.Engine, source, "performance")
			calls, complete := AllProjectCallers(context, source.Statements.Nodes[0])
			if complete != sample.complete || complete && len(calls) != 1 {
				t.Errorf("complete=%t, calls=%d", complete, len(calls))
			}
		})
	}
}

func TestSiblingUnicodeAndCommentedAlias(t *testing.T) {
	project := testprogram.New(t, map[string]string{"service.ts": "export function lireÉtat() {}"})
	source := project.File(t, "service.ts")
	context := rule.NewContext(project.Engine.Scan, project.Engine, source, "performance")
	const text = `import {lireÉtat /* note */ as run} from "../service"; run();`
	siblingConfigsCache.InProgram(context.Program, func() []SiblingConfigEntry {
		return []SiblingConfigEntry{{Files: []siblingFileRecord{
			{FileName: "/other/routes.ts", Text: text, Names: sharedmisc.CallerNames("/other/routes.ts", text)},
		}}}
	})
	target := source.Statements.Nodes[0]
	if len(siblingMatchesForName(context, target, "lireÉtat")) != 1 || !mayBeRenamed(context, target) {
		t.Error("missing Unicode sibling candidate or commented alias")
	}
}
