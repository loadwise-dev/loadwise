package queryloopsguard

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// A renamed binding runs the same sync hash, so the finding and its advice follow the export, not the local name.
func TestPasswordHashThroughRenamedBinding(t *testing.T) {
	const bcrypt = "export function hashSync(data: string, rounds: number): string; export function genSaltSync(rounds: number): string"
	for _, example := range []struct{ name, source, want string }{
		{"renamed import", "import { hashSync as digest } from 'bcrypt';\nexport async function save(secret: string) { return digest(secret, 10) }", "`bcrypt.digest` blocks"},
		{"destructured require", "const { hashSync: digest } = require('bcrypt');\nexport async function save(secret: string) { return digest(secret, 10) }", "await bcrypt.hash(password, rounds)"},
		{"arguments kept", "import { hashSync as digest } from '@node-rs/bcrypt';\nexport async function save(secret: string) { return digest(secret, 10) }", "`await hash(secret, 10)`"},
		{"other export under the name", "import { genSaltSync as hashSync } from 'bcrypt';\nexport async function save() { return hashSync(10) }", "performs synchronous setup"},
		{"local function", "function digest(secret: string) { return secret }\nexport async function save(secret: string) { return digest(secret) }", ""},
	} {
		t.Run(example.name, func(t *testing.T) {
			project := testprogram.New(t, map[string]string{
				"node_modules/bcrypt/index.d.ts": bcrypt, "node_modules/@node-rs/bcrypt/index.d.ts": bcrypt, "case.ts": example.source,
			})
			file := project.File(t, "case.ts")
			context := &model.PerformanceRuleContext{Context: rule.NewContext(project.Engine.Scan, project.Engine, file, "performance")}
			messages := []string{}
			context.Reporter = func(_ *rule.Context, report rule.Report) { messages = append(messages, report.Message) }
			tsx.ForEachDescendant(file.AsNode(), func(node *ast.Node) {
				if ast.IsCallExpression(node) {
					CheckPasswordHashing(node, context)
				}
			})
			got := strings.Join(messages, "\n")
			if (example.want == "") != (got == "") || !strings.Contains(got, example.want) {
				t.Errorf("messages %q, want %q", got, example.want)
			}
		})
	}
}

func TestHashThroughHelpersIsNotReportedInTests(t *testing.T) {
	const caller = "import { seedUser } from './users';\nexport async function save() { return seedUser('secret') }"
	project := testprogram.New(t, map[string]string{
		"node_modules/bcrypt/index.d.ts": "export function hashSync(data: string, rounds: number): string",
		"hash.ts":                        "import { hashSync as digest } from 'bcrypt';\nexport const hash = (secret: string) => digest(secret, 10)",
		"users.ts":                       "import { hash } from './hash';\nexport async function seedUser(secret: string) { return hash(secret) }",
		"save.ts":                        caller,
		"save.spec.ts":                   caller,
	})
	for name, want := range map[string]int{"save.ts": 1, "save.spec.ts": 0} {
		file := project.File(t, name)
		context := &model.PerformanceRuleContext{Context: rule.NewContext(project.Engine.Scan, project.Engine, file, "performance")}
		reports := 0
		context.Reporter = func(*rule.Context, rule.Report) { reports++ }
		tsx.ForEachDescendant(file.AsNode(), func(node *ast.Node) {
			if ast.IsCallExpression(node) {
				CheckPasswordHashing(node, context)
			}
		})
		if reports != want {
			t.Errorf("%s: %d reports, want %d", name, reports, want)
		}
	}
}
