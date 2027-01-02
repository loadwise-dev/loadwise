package frontendfrontend

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func TestLayoutAdviceForReadBeforeWrite(t *testing.T) {
	const source = `function position(cards: HTMLElement[]) {
		for (const card of cards) {
			card.style.left = card.offsetWidth + "px";
		}
	}`
	project := testprogram.New(t, map[string]string{"position.ts": source}, func(options *core.CompilerOptions) {
		options.Lib = []string{"lib.dom.d.ts", "lib.esnext.d.ts"}
	})
	file := project.File(t, "position.ts")
	context := rule.NewContext(project.Engine.Scan, project.Engine, file, "performance")
	var message string
	context.Reporter = func(_ *rule.Context, report rule.Report) {
		message = report.Message
	}
	for _, node := range tsx.Preorder(file) {
		if IsLoop(node) {
			CheckLayoutThrashing(node, context)
		}
	}
	if !strings.Contains(message, "can trigger") || !strings.Contains(message, "independent measurements") {
		t.Errorf("layout advice should qualify the risk and when to batch reads: %q", message)
	}
}
