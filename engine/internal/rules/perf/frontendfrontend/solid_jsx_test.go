package frontendfrontend

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
)

func TestSolidJSXEvidenceForNestedComponents(t *testing.T) {
	const component = "export function Panel() { const Row = () => <button />; return <Row /> }"
	const solidImport = "import { For } from 'solid-js';"
	for _, sample := range []struct {
		project, prefix string
		wantSolid       bool
	}{
		{"solid-js", solidImport, true},
		{"solid-js", "", true},
		{"react", "/** @jsxImportSource solid-js */", true},
		{"solid-js", "/** @jsxImportSource react */", false},
		{"solid-js", solidImport + "import React from 'react';", false},
		{"solid-js", "import { jsx } from 'react/jsx-runtime';", false},
		{"solid-js", "import { h } from 'preact';", false},
		{"", solidImport, false},
		{"", "const note = '@jsxImportSource solid-js';", false},
		{"", "", false},
	} {
		file := parse(t, "/panel.tsx", sample.prefix+"\n"+component)
		options := &core.CompilerOptions{JsxImportSource: sample.project}
		if got := usesSolidJSX(file, options); got != sample.wantSolid {
			t.Errorf("project %q with %q: got %v, want %v", sample.project, sample.prefix, got, sample.wantSolid)
		}
	}
}
