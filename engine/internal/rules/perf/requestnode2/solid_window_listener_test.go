package requestnode2

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/evidence"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func TestSolidWindowListener(t *testing.T) {
	const source = `import { onMount as mount, onCleanup } from "solid-js";
import { onMount as svelteMount } from "svelte";
const shared = () => {};
export const Panel = (props: Props) => {
  mount(() => {
    window.addEventListener("message", receive);
    observer.observe(element);
  });
  const receive = () => props.update();
  onCleanup(() => observer.disconnect());
  return (<main />);
};
function Other() {
  const removed = () => {};
  const escaped = () => {};
  const once = () => {};
  const local = () => {};
  const deferred = () => {};
  const svelte = () => {};
  mount(() => {
    window.addEventListener("removed", removed);
    window.addEventListener("escaped", escaped);
    window.addEventListener("once", once, {once:true});
    window.addEventListener("module", shared);
    element.addEventListener("local", local);
    later(() => window.addEventListener("nested", deferred));
  });
  onCleanup(() => window.removeEventListener("removed", removed));
  releaseLater(escaped);
  svelteMount(() => { window.addEventListener("svelte", svelte); });
  return <main />;
}
function Local(window: Window) {
  const local = () => {};
  mount(() => { window.addEventListener("shadow", local); });
  return <main />;
}
function Shadow(mount: Function) {
  const local = () => {};
  mount(() => { window.addEventListener("unrelated", local); });
  return <main />;
}`
	project := testprogram.New(t, map[string]string{"Panel.tsx": source}, func(options *core.CompilerOptions) {
		options.Lib = append(options.Lib, "lib.dom.d.ts")
	})
	file := project.File(t, "Panel.tsx")
	for _, proofOnly := range []bool{false, true} {
		project.Engine.Scan.ProofOnlyRules = map[string]bool{"node-event-listener-leak": proofOnly}
		context := rule.NewContext(project.Engine.Scan, project.Engine, file, "performance")
		var confirmed []string
		context.Reporter = func(_ *rule.Context, report rule.Report) {
			if report.Details != nil && report.Details.String("confidenceReason") == evidence.UnreleasedListener {
				confirmed = append(confirmed, tsx.Arguments(report.Node)[0].Text())
			}
		}
		for _, node := range tsx.Preorder(file) {
			if ast.IsCallExpression(node) {
				checkNodeEventListenerLeak(node, context)
			}
		}
		if !slices.Equal(confirmed, []string{"message"}) {
			t.Errorf("proofOnly=%v confirmed %v", proofOnly, confirmed)
		}
	}
}
