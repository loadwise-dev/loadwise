package frontendfrontend

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

func TestServerOnlyNeedsProof(t *testing.T) {
	const nested = "const Row = () => <i/>; return <Row/>; }"
	const asyncChild = "export async function Remote() { return <b/> }\n"
	for _, sample := range []struct {
		name, source string
		serverOnly   bool
	}{
		{"async component", "export default async function Page() { " + nested, true},
		{"server-only marker", "import 'server-only';\nexport function Panel() { " + nested, true},
		{"renders async component", asyncChild + "export function Panel() { const Row = () => <Remote/>; return <Row/>; }", true},
		{"imports async component", "import {Loaded} from './loaded';\nexport function Panel() { const Row = () => <Loaded/>; return <Row/>; }", true},
		{"plain component", "export function Panel() { " + nested, false},
		{"client directive", "'use client';\nimport 'server-only';\nexport async function Panel() { " + nested, false},
		{"async helper", "export async function openDialog() { " + nested, false},
		{"async callback beside", asyncChild + "export function Panel() { const load = async () => 1; " + nested, false},
	} {
		t.Run(sample.name, func(t *testing.T) {
			project := testprogram.New(t, map[string]string{
				"panel.tsx":  sample.source,
				"loaded.tsx": "export const Loaded = async () => <p/>;",
			})
			file := project.File(t, "panel.tsx")
			row := testprogram.Find(file, func(node *ast.Node) bool {
				return ast.IsVariableDeclaration(node) && node.Name().Text() == "Row"
			})
			context := rule.NewContext(project.Engine.Scan, project.Engine, file, "performance")
			if got := serverOnlyReason(enclosingFunction(row), context) != ""; got != sample.serverOnly {
				t.Errorf("server only = %v, want %v", got, sample.serverOnly)
			}
		})
	}
}
