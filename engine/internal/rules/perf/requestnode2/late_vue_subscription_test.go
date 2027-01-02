package requestnode2

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/evidence"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func TestLateVueSubscription(t *testing.T) {
	const source = `<script setup lang="ts">
		import { onMounted, onUnmounted } from "vue";
		import { bus } from "./events";
		let dispose: () => void;
		let disposed = false;
		const cancelled = { value: false };
		function render() {}
		function fail(): never { throw new Error(); }
		async function initialize() {
			await loadProfile();
			bus.emit("ready");
		}
		onMounted(async () => {
			await initialize();
			if (show) { render(); }
			dispose = bus.on("update", () => { refresh(); });
		});
		onUnmounted(() => {
			if (dispose) { dispose(); }
		});
	</script>`
	for _, sample := range []struct {
		name, before, after string
		confirm             bool
	}{
		{"late subscription", "", "", true},
		{"immediate after await", "if (show) { render(); }", "", true},
		{"module script", "script setup", "script", false},
		{"unverified hooks", `from "vue"`, `from "./hooks"`, false},
		{"local emitter", `import { bus } from "./events";`, "const bus = createBus();", false},
		{"no suspension", "await initialize();", "", false},
		{"sync helper", "await loadProfile();", "", false},
		{"mount guard", "if (show) { render(); }", "if (!active) return;", false},
		{"nonreturning guard", "if (show) { render(); }", "if (disposed) { fail(); }", false},
		{"unknown guard", "render();", "unknownAction();", false},
		{"teardown flag", "if (dispose)", "disposed = true; if (dispose)", false},
		{"teardown ref", "if (dispose)", "cancelled.value = true; if (dispose)", false},
		{"guarded registration", "dispose = bus.on", "if (active) dispose = bus.on", false},
		{"later disposal", "refresh(); });", "refresh(); }); if (!active) dispose();", false},
		{"termination", "if (dispose)", "bus.clear(); if (dispose)", false},
		{"deferred release", "onUnmounted(() =>", "onUnmounted(async () =>", false},
		{"shadowed handle", "if (dispose)", "const dispose = stopOther; if (dispose)", false},
		{"one shot", "bus.on(", "bus.once(", false},
		{"signal", "refresh(); });", "refresh(); }, { signal });", false},
		{"template consumer", "</script>", "</script><template>{{ dispose }}</template>", false},
	} {
		t.Run(sample.name, func(t *testing.T) {
			page := strings.Replace(source, sample.before, sample.after, 1)
			script, err := sharedmisc.ExtractComponentScript("Panel.vue", page)
			if err != nil || script == nil {
				t.Fatalf("extracting script: %v", err)
			}
			filename := "Panel.vue.loadwise-script" + script.Extension
			project := testprogram.New(t, map[string]string{
				"Panel.vue": page, filename: script.Text,
				"events.ts": "export const bus = createEventBus();",
			})
			file := project.File(t, filename)
			for _, proofOnly := range []bool{false, true} {
				scan := project.Engine.Scan
				scan.ProofOnlyRules = map[string]bool{"node-event-listener-leak": proofOnly}
				context := rule.NewContext(scan, project.Engine, file, "performance")
				confirmed := false
				context.Reporter = func(_ *rule.Context, report rule.Report) {
					if report.Details != nil && report.Details.String("confidence") == "confirmed" {
						confirmed = true
						if report.Details.String("confidenceReason") != evidence.UnreleasedListener ||
							!strings.Contains(report.Message, "cleanup runs before") {
							t.Errorf("unexpected evidence for %s", report.Message)
						}
					}
				}
				for _, node := range tsx.Preorder(file) {
					if ast.IsCallExpression(node) {
						checkNodeEventListenerLeak(node, context)
					}
				}
				if confirmed != sample.confirm {
					t.Errorf("proofOnly=%v confirmed=%v, want %v", proofOnly, confirmed, sample.confirm)
				}
			}
		})
	}
}
