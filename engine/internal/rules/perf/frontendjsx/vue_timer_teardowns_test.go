package frontendjsx

import (
	"fmt"
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func TestVueTimerTeardownsMatchBindingsAndSnapshots(t *testing.T) {
	lines := cleanupReports(t, `import { onMounted, onUnmounted } from "vue";
declare const tick: () => void, state: { timer: number }, client: any;
export function setup() {
	let timer: number, other: number, shadowed: number, stale: number;
	onMounted(() => { timer = setInterval(tick, 1000); });
	onMounted(() => { other = setInterval(tick, 1000); });
	onMounted(() => { shadowed = setInterval(tick, 1000); });
	onMounted(() => { stale = setInterval(tick, 1000); });
	onMounted(() => { state.timer = setInterval(tick, 1000); });
	onUnmounted(() => {
		const saved = timer;
		clearTimeout(saved);
		client.clearInterval(other);
		const shadowed = 0;
		clearInterval(shadowed);
		stale = 0;
		clearInterval(stale);
		clearInterval(state.timer);
	});
}
`, checkVueMount)
	if want := []int{6, 7, 8}; !slices.Equal(lines, want) {
		t.Errorf("reported lines = %v, want %v", lines, want)
	}
}

func TestVueTimerTeardownsKeepArraySlotFallback(t *testing.T) {
	lines := cleanupReports(t, `import { onMounted, onUnmounted } from "vue";
declare const tick: () => void;
export function setup() {
	let direct: number, released: number[], kept: number[];
	onMounted(() => { direct = setInterval(tick, 1000); });
	onMounted(() => { released = [0, setInterval(tick, 1000)]; });
	onMounted(() => { kept = [setInterval(tick, 1000), 0]; });
	onUnmounted(() => clearInterval(direct));
	onUnmounted(() => clearInterval(released[1]));
	onUnmounted(() => clearInterval(kept[1]));
}
`, checkVueMount)
	if want := []int{7}; !slices.Equal(lines, want) {
		t.Errorf("reported lines = %v, want %v", lines, want)
	}
}

func BenchmarkVueTimerTeardowns(b *testing.B) {
	for _, mounts := range []int{250, 1000, 2000} {
		b.Run(fmt.Sprintf("mounts=%d", mounts), func(b *testing.B) {
			source := `import { onMounted, onUnmounted } from "vue";
declare const tick: () => void;
export function setup() {
` + numbered(mounts, "let timer#: any, other#: any; onMounted(() => { timer# = setInterval(tick, 1000); }); onUnmounted(() => { clearInterval(other#); });") + "}\n"
			project := testprogram.New(b, map[string]string{"component.ts": source}, func(options *core.CompilerOptions) {
				options.Lib = []string{"lib.es2022.d.ts", "lib.dom.d.ts"}
			})
			file := project.File(b, "component.ts")
			context := rule.NewContext(project.Engine.Scan, project.Engine, file, "perf")
			reports := 0
			context.Reporter = func(_ *rule.Context, _ rule.Report) { reports++ }
			for b.Loop() {
				reports = 0
				for _, node := range tsx.Preorder(file) {
					checkVueMount(node, context)
				}
				if reports != mounts {
					b.Fatalf("%d reports, want %d", reports, mounts)
				}
			}
		})
	}
}
