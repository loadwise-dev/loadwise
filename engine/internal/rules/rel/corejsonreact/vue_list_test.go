package corejsonreact

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
)

func TestVueListKeyMessageDoesNotNameReact(t *testing.T) {
	for manifest, neutral := range map[string]bool{
		`{"dependencies":{"vue":"2.5.2"},"devDependencies":{"@vue/babel-preset-jsx":"1.2.4"}}`: true,
		`{"dependencies":{"react":"18.0.0"}}`:                                                  false,
	} {
		project := testprogram.New(t, map[string]string{
			"app/columns.jsx":  "export const cell = (h, rows) => <ul>{rows.map(row => <Row value={row} />)}</ul>;",
			"app/package.json": manifest,
		}, func(options *core.CompilerOptions) {
			options.Jsx, options.AllowJs = core.JsxEmitPreserve, core.TSTrue
		})
		context := rule.NewContext(project.Engine.Scan, project.Engine, project.File(t, "app/columns.jsx"), "reliability")
		messages := 0
		for _, finding := range checkReactBugs(context, "app/columns.jsx", "") {
			if finding.RuleID() != "react-list-missing-key" {
				continue
			}
			messages++
			if strings.Contains(finding.String("message"), "React") == neutral || finding.String("contextualReason") != "" {
				t.Errorf("%s: message %q, reason %q", manifest, finding.String("message"), finding.String("contextualReason"))
			}
		}
		if messages != 1 {
			t.Errorf("%s: %d findings, want 1", manifest, messages)
		}
	}
}
