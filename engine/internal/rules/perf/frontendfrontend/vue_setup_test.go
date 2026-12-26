package frontendfrontend

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

func TestVueSetupRunsOnce(t *testing.T) {
	const row = "const Row = () => <i/>; "
	const rendersLater = row + "return () => <Row/>; }"
	for _, sample := range []struct {
		name, source string
		once         bool
	}{
		{"setup property", "export default defineComponent({ setup: () => { " + rendersLater + " });", true},
		{"setup function", "export default defineComponent(() => { " + rendersLater + ");", true},
		{"render function", "export default defineComponent({ render: () => { " + row + "return <Row/>; } });", false},
		{"function returned from setup", "export default defineComponent({ setup: () => { return () => { " + row + "return <Row/>; }; } });", false},
		{"functional component", "export function Panel() { " + row + "return <Row/>; }", false},
	} {
		t.Run(sample.name, func(t *testing.T) {
			file := testprogram.New(t, map[string]string{"panel.tsx": sample.source}).File(t, "panel.tsx")
			declaration := testprogram.Find(file, func(node *ast.Node) bool {
				return ast.IsVariableDeclaration(node) && node.Name().Text() == "Row"
			})
			if got := vueSetupReason(enclosingFunction(declaration)) != ""; got != sample.once {
				t.Errorf("runs once = %v, want %v", got, sample.once)
			}
		})
	}
}
