package corejsonreact

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
)

func TestVueProjectOptionsRenderListKeys(t *testing.T) {
	const vueComponentWithMixin = `import dict from './dict';
export default {
  name: 'dict-select',
  mixins: [dict],
  render() {
    return <el-select vModel={this.value}>{this.options.map(item => <el-option label={item.label} value={item.value} />)}</el-select>;
  }
};`
	const vueComponentWithDirective = `export default {
  render() {
    return <div vShow={this.visible}>{this.items.map(item => <span>{item}</span>)}</div>;
  }
};`
	const reactComponent = `export function Select({ options }) {
  return <select>{options.map(item => <option value={item.value}>{item.label}</option>)}</select>;
}`
	const vueWithReactImport = `import React from 'react';
export default {
  name: 'dict-select',
  mixins: [{}],
  render() {
    return <el-select vModel={this.value}>{this.options.map(item => <el-option label={item.label} value={item.value} />)}</el-select>;
  }
};`

	for _, tc := range []struct {
		name     string
		source   string
		manifest string
		wantHide bool
	}{
		{"vue mixin component in vue-only project", vueComponentWithMixin, `{"dependencies":{"vue":"^2.6.11"}}`, true},
		{"props then dynamic mixins", `export default { props: ['rows'], mixins: other, render() { return this.rows.map(row => <span>{row}</span>) } }`, `{"dependencies":{"vue":"^2.6.11"}}`, true},
		{"mixins then dynamic props", `export default { mixins: [other], props: fields, render() { return this.rows.map(row => <span>{row}</span>) } }`, `{"dependencies":{"vue":"^2.6.11"}}`, true},
		{"vue directive component in vue-only project", vueComponentWithDirective, `{"dependencies":{"vue":"^2.6.11"}}`, true},
		{"vue mixin component in project with react stays visible", vueComponentWithMixin, `{"dependencies":{"vue":"^2.6.11","react":"^18.0.0"}}`, false},
		{"vue mixin component importing react stays visible", vueWithReactImport, `{"dependencies":{"vue":"^2.6.11"}}`, false},
		{"plain function component in vue-only project stays visible", reactComponent, `{"dependencies":{"vue":"^2.6.11"}}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			project := testprogram.New(t, map[string]string{
				"app/comp.jsx":     tc.source,
				"app/package.json": tc.manifest,
			}, func(options *core.CompilerOptions) {
				options.Jsx, options.AllowJs = core.JsxEmitPreserve, core.TSTrue
			})
			context := rule.NewContext(project.Engine.Scan, project.Engine, project.File(t, "app/comp.jsx"), "reliability")
			var reasons []string
			for _, finding := range checkReactBugs(context, "app/comp.jsx", "") {
				if finding.RuleID() == "react-list-missing-key" {
					reasons = append(reasons, finding.String("contextualReason"))
				}
			}
			if len(reasons) != 1 {
				t.Fatalf("got %d findings, want 1", len(reasons))
			}
			gotHide := strings.Contains(reasons[0], "Vue")
			if gotHide != tc.wantHide {
				t.Errorf("got contextualReason=%q (hide=%v), want hide=%v", reasons[0], gotHide, tc.wantHide)
			}
		})
	}
	t.Run("root vue with subpackage react stays visible", func(t *testing.T) {
		project := testprogram.New(t, map[string]string{
			"package.json":     `{"dependencies":{"vue":"^3.0.0"}}`,
			"web/package.json": `{"dependencies":{"react":"^18.0.0"}}`,
			"web/comp.jsx":     vueComponentWithMixin,
		}, func(options *core.CompilerOptions) {
			options.Jsx, options.AllowJs = core.JsxEmitPreserve, core.TSTrue
		})
		context := rule.NewContext(project.Engine.Scan, project.Engine, project.File(t, "web/comp.jsx"), "reliability")
		var reasons []string
		for _, finding := range checkReactBugs(context, "web/comp.jsx", "") {
			if finding.RuleID() == "react-list-missing-key" {
				reasons = append(reasons, finding.String("contextualReason"))
			}
		}
		if len(reasons) != 1 || strings.Contains(reasons[0], "Vue") {
			t.Errorf("got reasons=%v, want 1 visible finding", reasons)
		}
	})
}
