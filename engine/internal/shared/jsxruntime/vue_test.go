package jsxruntime

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
)

func TestVueNeedsACompilerAndNoReact(t *testing.T) {
	const view = "export const column = { render(h) { return <b/>; } };"
	const vue2 = `{"dependencies":{"vue":"2.5.2"},"devDependencies":{"@vue/babel-preset-jsx":"1.2.4"}}`
	const vue3 = `{"dependencies":{"vue":"^3.4.0","@vitejs/plugin-vue-jsx":"4.0.0"}}`
	for _, sample := range []struct {
		name, source, root, own, runtime string
		vue, identity                    bool
	}{
		{"vue 2", view, `{}`, vue2, "", true, true},
		{"vue 3 mounts a new type again", view, `{}`, vue3, "", true, false},
		{"compiler in the workspace root", view, `{"devDependencies":{"@vue/babel-plugin-jsx":"1.0.0"}}`, `{"dependencies":{"vue":"3"}}`, "", true, false},
		{"vue without a JSX compiler", view, `{}`, `{"dependencies":{"vue":"2.5.2"}}`, "", false, false},
		{"react beside vue", view, `{"dependencies":{"react":"18"}}`, vue2, "", false, false},
		{"react import", "import {useState} from 'react';\n" + view, `{}`, vue2, "", false, false},
		{"pragma", "/** @jsxImportSource react */\n" + view, `{}`, vue2, "", false, false},
		{"configured source", view, `{}`, vue2, "react", false, false},
	} {
		t.Run(sample.name, func(t *testing.T) {
			project := testprogram.New(t, map[string]string{"app/view.jsx": sample.source, "app/package.json": sample.own, "package.json": sample.root},
				func(options *core.CompilerOptions) {
					options.Jsx, options.JsxImportSource, options.AllowJs = core.JsxEmitPreserve, sample.runtime, core.TSTrue
				})
			context := rule.NewContext(project.Engine.Scan, project.Engine, project.File(t, "app/view.jsx"), "reliability")
			if got := CompilesForVue(context, ""); got != sample.vue {
				t.Errorf("compiles for Vue = %v, want %v", got, sample.vue)
			}
			if got := Vue2Reason(context, "") != ""; got != sample.identity {
				t.Errorf("identity reason = %v, want %v", got, sample.identity)
			}
		})
	}
}
