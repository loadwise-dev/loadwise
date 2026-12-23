package corejsonreact

import (
	"strings"
	"testing"
)

func TestPreactListKeyMessages(t *testing.T) {
	const component = "import { Component } from 'preact';"
	const translation = "import { Text } from 'preact-i18n';"
	const example = `
export function List({items}: any) {
  return <div>{items.map(item => <Row />)}
    {items.map(item => <><Divider /><Row key={item.id} /></>)}
    {items.map(item => <Row key={item.id} />)}
  </div>;
}`
	for _, sample := range []struct {
		prefix, project string
		neutral         bool
	}{
		{component, "", true},
		{translation, "", true},
		{"import * as preact from 'preact';", "", true},
		{"import Router from 'preact-router';", "", true},
		{"/** @jsx h */\nimport { h } from 'preact';", "", true},
		{"import { useMemo } from 'preact/hooks';", "", true},
		{"", "preact", true},
		{"/** @jsxImportSource preact */\n", "react", true},
		{"/** @jsxImportSource react */\n" + component, "preact", false},
		{"/** @jsx React.createElement */\n" + component, "", false},
		{component, "react", false},
		{"import React from 'react';" + translation, "", false},
		{component + "import { createRoot } from 'react-dom/client';", "", false},
		{"import type { Component } from 'preact';", "", false},
		{"import { type Component } from 'preact';", "", false},
		{"import 'preact';", "", false},
		{"import { Component } from 'preact-other';", "", false},
		{"", "", false},
	} {
		context := reactTestContext(t, "/list.tsx", sample.prefix+example)
		var count int
		for _, finding := range checkReactBugs(context, "list.tsx", sample.project) {
			if finding.RuleID() != "react-list-missing-key" {
				continue
			}
			message := finding.String("message")
			if strings.Contains(message, "React") == sample.neutral || sample.neutral && !strings.Contains(message, "stable") {
				t.Errorf("unexpected message for %q in %q: %s", sample.prefix, sample.project, message)
			}
			count++
		}
		if count != 2 {
			t.Errorf("expected two key warnings for %q in %q, got %d", sample.prefix, sample.project, count)
		}
	}
}
