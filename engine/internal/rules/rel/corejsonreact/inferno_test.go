package corejsonreact

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
)

func TestInfernoListKeyMessages(t *testing.T) {
	const component = "import { Component } from 'inferno';"
	const example = `
export class List extends Component {
  render() {
    const items: any = this.props.items;
    return <div>{items.map(item => <Row />)}
      {items.map(item => <><Divider /><Row key={item.id} /></>)}
      {items.map(item => <Row key={item.id} />)}
    </div>;
  }
}`
	for _, sample := range []struct {
		prefix, types string
		neutral       bool
	}{
		{component, "inferno", true},
		{component, "react", false},
		{"import { Component } from 'react';", "inferno", false},
		{"import React from 'react';" + component, "inferno", false},
		{"/** @jsxImportSource react */\n" + component, "inferno", false},
		{"import type { Component } from 'inferno';", "inferno", false},
	} {
		context := reactTestContext(t, "/list.tsx", sample.prefix+example)
		context.Program.Options.Jsx = core.JsxEmitPreserve
		context.Program.Options.Types = []string{sample.types}
		var messages []string
		for _, finding := range checkReactBugs(context, "list.tsx", "") {
			if finding.RuleID() == "react-list-missing-key" {
				messages = append(messages, finding.String("message"))
			}
		}
		if len(messages) != 2 {
			t.Fatalf("expected two warnings, got %v", messages)
		}
		for _, message := range messages {
			if !strings.Contains(message, "key") || strings.Contains(message, "React") == sample.neutral {
				t.Errorf("unexpected message for %q with %s: %q", sample.prefix, sample.types, message)
			}
		}
		if sample.neutral && !strings.Contains(messages[1], "children") {
			t.Error("explain why a child key is insufficient")
		}
	}
}
