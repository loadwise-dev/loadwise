package jsxruntime

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
)

func TestOptionsOfThePackage(t *testing.T) {
	const classic = `{"compilerOptions":{"jsx":"react","jsxFactory":"emit"}}`
	for _, sample := range []struct {
		name, root, want string
		files            map[string]string
	}{
		{"package config", "", "emit", map[string]string{"part/tsconfig.json": classic}},
		{"inherited", "", "emit", map[string]string{"part/tsconfig.json": `{"extends":"../base.json"}`, "base.json": classic}},
		{"scan config wins", "h", "h", map[string]string{"part/tsconfig.json": classic}},
		{"unset", "", "", map[string]string{"part/tsconfig.json": "{}", "tsconfig.json": classic}},
	} {
		t.Run(sample.name, func(t *testing.T) {
			sample.files["part/view.tsx"] = "export const a = <b/>;"
			project := testprogram.New(t, sample.files, func(options *core.CompilerOptions) { options.JsxFactory = sample.root })
			context := rule.NewContext(project.Engine.Scan, project.Engine, project.File(t, "part/view.tsx"), "reliability")
			if got := Options(context).JsxFactory; got != sample.want {
				t.Errorf("factory %q, want %q", got, sample.want)
			}
		})
	}
}
