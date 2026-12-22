package coreproject

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/scanner"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func TestSuperagentAgentsWithExternalOrPluginDefaultsAreNotRedirectClients(t *testing.T) {
	project := testprogram.New(t, map[string]string{"case.ts": `import superagent from 'superagent';
export const shared = superagent.agent();
const plugin = (request) => request.set('User-Agent', 'preview');
async function preview() {
  const local = superagent.agent();
  await local.get('https://example.test/status');
  const configured = superagent.agent().use(plugin);
  await configured.get('https://example.test/status');
  const configuredLater = superagent.agent();
  configuredLater.use(plugin);
  await configuredLater.get('https://example.test/status');
  await shared.get('https://example.test/status');
}`})
	file := project.File(t, "case.ts")
	lines := []int{}
	tsx.ForEachDescendant(file.AsNode(), func(node *ast.Node) {
		if ast.IsCallExpression(node) && ast.IsPropertyAccessExpression(node.Expression()) &&
			node.Expression().Name().Text() == "get" && AgentRedirectClient(node, project.Checker) != nil {
			line, _ := scanner.GetECMALineAndUTF16CharacterOfPosition(file, scanner.SkipTrivia(file.Text(), node.Pos()))
			lines = append(lines, int(line)+1)
		}
	})
	if !slices.Equal(lines, []int{6}) {
		t.Errorf("redirect client calls on lines %v", lines)
	}
}
