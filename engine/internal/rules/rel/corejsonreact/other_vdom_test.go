package corejsonreact

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
)

// listKeyFindings are the reasons of the file's list-key findings, "" for one shown by default.
func listKeyFindings(t *testing.T, source string, factory string) []string {
	t.Helper()
	context := reactTestContext(t, "/list.tsx", source)
	if factory != "" {
		context.Program.Options.Jsx = core.JsxEmitReact
		context.Program.Options.JsxFactory = factory
	}
	var reasons []string
	for _, finding := range checkReactBugs(context, "list.tsx", "") {
		if finding.RuleID() == "react-list-missing-key" {
			reasons = append(reasons, finding.String("contextualReason"))
		}
	}
	return reasons
}

func TestListKeysOfAnotherVirtualDOM(t *testing.T) {
	const list = "\ndeclare const Row: any;\nexport function List(props: any) {\n  const items: any = props.items;\n  return <div>{items.map((item: any) => <Row />)}</div>;\n}\n"
	for _, sample := range []struct {
		source, factory string
		hidden          bool
	}{
		{"import h from 'mithril/hyperscript';" + list, "h", true},
		{"import m from 'mithril';" + list, "m", true},
		{"import { h } from 'hyperapp';" + list, "h", true},
		{"/** @jsx h */\nimport { h } from 'snabbdom';" + list, "", true},
		{"import { h } from 'preact';" + list, "h", false},
		{"import React from 'react';" + list, "React.createElement", false},
		{"import h from 'mithril/hyperscript';\nimport React from 'react';" + list, "", false},
		{"import type h from 'mithril/hyperscript';" + list, "h", false},
	} {
		reasons := listKeyFindings(t, sample.source, sample.factory)
		if len(reasons) != 1 || (reasons[0] != "") != sample.hidden {
			t.Errorf("%q with factory %q: reasons %q", sample.source, sample.factory, reasons)
		}
	}
}
