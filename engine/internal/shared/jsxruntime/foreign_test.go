package jsxruntime

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
)

func TestForeignReasonNeedsConfigurationAndManifest(t *testing.T) {
	const foreignOnly = `{"dependencies":{"tiny-dom":"1.0.0"}}`
	const withReact = `{"dependencies":{"tiny-dom":"1.0.0","react":"18.0.0"}}`
	const imported = "import {m} from 'tiny-dom';\nexport const a = <b/>;"
	const classic = "m"
	for _, sample := range []struct {
		name, source, manifest, factory, runtime string
		foreign                                  bool
	}{
		{"classic factory", imported, foreignOnly, classic, "", true},
		{"pragma factory", "/** @jsx m */\n" + imported, foreignOnly, "", "", true},
		{"automatic runtime", "export const a = <b/>;", foreignOnly, "", "tiny-dom", true},
		{"subpath runtime", "/** @jsxImportSource tiny-dom/html */\nexport const a = <b/>;", foreignOnly, "", "", true},
		{"react declared", imported, withReact, classic, "", false},
		{"react factory", "import React from 'react';\nexport const a = <b/>;", `{"dependencies":{"react":"18"}}`, "React.createElement", "", false},
		{"preact", "import {h} from 'preact';\nexport const a = <b/>;", `{"dependencies":{"preact":"10"}}`, "h", "", false},
		{"re-exported React", "import * as React from 'tiny-dom/react';\nexport const a = <b/>;", foreignOnly, "React.createElement", "", false},
		{"re-exported React runtime", "import {useState} from 'tiny-dom/shared/react';\nexport const a = <b/>;", foreignOnly, "", "tiny-dom", false},
		{"undeclared alias", imported, `{}`, classic, "", false},
		{"workspace wrapper", imported, `{"dependencies":{"tiny-dom":"workspace:*"}}`, classic, "", false},
		{"npm workspace wrapper", imported, `{"dependencies":{"tiny-dom":"*"}}`, classic, "", false},
		{"portal wrapper", imported, `{"dependencies":{"tiny-dom":"portal:../tiny-dom"}}`, classic, "", false},
		{"alias that may be React", imported, `{"dependencies":{"tiny-dom":"npm:react@18"}}`, classic, "", false},
		{"caret range", imported, `{"dependencies":{"tiny-dom":"^1.2.0"}}`, classic, "", true},
		{"vue runtime", "export const a = <b/>;", `{"dependencies":{"vue":"^3.4.0"}}`, "", "vue", false},
		{"inferno factory", "import {createElement} from 'inferno-create-element';\nexport const a = <b/>;", `{"dependencies":{"inferno":"8.2.0","inferno-create-element":"8.2.0"}}`, "createElement", "", false},
		{"local factory", "import {m} from './m';\nexport const a = <b/>;", foreignOnly, classic, "", false},
		{"unresolved global factory", "export const a = <b/>;", foreignOnly, classic, "", false},
		{"no configuration", imported, foreignOnly, "", "", false},
	} {
		t.Run(sample.name, func(t *testing.T) {
			project := testprogram.New(t, map[string]string{"view.tsx": sample.source, "package.json": sample.manifest},
				func(options *core.CompilerOptions) {
					options.Jsx = core.JsxEmitReact
					if sample.runtime != "" {
						options.Jsx = core.JsxEmitReactJSX
					}
					options.JsxFactory, options.JsxImportSource = sample.factory, sample.runtime
				})
			context := rule.NewContext(project.Engine.Scan, project.Engine, project.File(t, "view.tsx"), "reliability")
			if got := ForeignReason(context, sample.runtime) != ""; got != sample.foreign {
				t.Errorf("foreign = %v, want %v", got, sample.foreign)
			}
		})
	}
}
