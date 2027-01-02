package frontendfrontend2

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/evidence"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func TestVueSetupResizeListener(t *testing.T) {
	const register = `window.addEventListener("resize", adjust);`
	for name, sample := range map[string]struct {
		page, setup, body, extra, want string
	}{
		"local handler":    {"Panel.vue", "setup", register + "adjust();", "", confirmed},
		"released":         {"Panel.vue", "setup", register, `onBeforeUnmount(() => window.removeEventListener("resize", adjust));`, noFinding},
		"exposed":          {"Panel.vue", "setup", register, "defineExpose({ adjust });", unproven},
		"aliased":          {"Panel.vue", "setup", register, "const saved = adjust;", unproven},
		"once":             {"Panel.vue", "setup", `window.addEventListener("resize", adjust, {once:true});`, "", unproven},
		"signal":           {"Panel.vue", "setup", `window.addEventListener("resize", adjust, {signal});`, "", unproven},
		"module script":    {"Panel.vue", "", register, "", unproven},
		"application root": {"App.vue", "setup", register, "", unproven},
		"another event":    {"Panel.vue", "setup", `window.addEventListener("scroll", adjust);`, "", unproven},
	} {
		t.Run(name, func(t *testing.T) {
			source := `<script lang="ts" ` + sample.setup + `>
				import { onMounted, onBeforeUnmount, ref } from "vue";
				const height = ref(0);
				onMounted(() => { ` + sample.body + ` });
				function adjust() { height.value = window.innerHeight; }
				` + sample.extra + `
			</script><template><span>{{ height }}</span></template>`
			script, err := sharedmisc.ExtractComponentScript(sample.page, source)
			if err != nil || script == nil {
				t.Fatalf("extracting script: %v", err)
			}
			filename := sample.page + ".loadwise-script" + script.Extension
			project := testprogram.New(t, map[string]string{sample.page: source, filename: script.Text}, func(options *core.CompilerOptions) {
				options.Lib = []string{"lib.dom.d.ts", "lib.esnext.d.ts"}
			})
			file := project.File(t, filename)
			context := rule.NewContext(project.Engine.Scan, project.Engine, file, "performance")
			got := noFinding
			context.Reporter = func(_ *rule.Context, report rule.Report) {
				if report.RuleID != "vue-watch-missing-cleanup" {
					return
				}
				got = unproven
				if report.Details != nil && report.Details.String("confidence") == confirmed {
					got = confirmed
					if evidence.UnreleasedVueResize == "" || report.Details.String("confidenceReason") != evidence.UnreleasedVueResize || report.ContextualReason != "" {
						t.Error("confirmation does not match the visibility contract")
					}
				}
			}
			for _, node := range tsx.Preorder(file) {
				CheckFrontendNode(node, context)
			}
			if got != sample.want {
				t.Errorf("got %q, want %q", got, sample.want)
			}
		})
	}
}
