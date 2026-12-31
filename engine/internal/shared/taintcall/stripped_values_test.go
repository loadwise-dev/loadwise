package taintcall_test

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/taintcall"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
)

func TestStrippedValues(t *testing.T) {
	const sql, shell, html = model.SinkKindSQL, model.SinkKindShell, model.SinkKindHTML
	for _, test := range []struct {
		value  string
		kind   model.SinkKind
		traced bool
	}{
		{"name.replace(/[^a-z0-9_]/gi, '')", sql, false},
		{"name.trim().replace(/[^a-zA-Z0-9_]+/g, '_')", sql, false},
		{"name.replace(/\\W/g, '')", sql, false},
		{"name.replaceAll(/\\D/g, '')", sql, false},
		{"name.replace(/[^\\w-]/g, '')", shell, false},
		{"name.replace(/[^\\w -]/g, '')", html, false},

		{"name.replace(/[^a-z0-9_]/i, '')", sql, true},
		{"name.replace(/[^a-z0-9_]/giy, '')", sql, true},
		{"name.replace(/[^a-z0-9_-]/gi, '')", sql, true},
		{"name.replace(/[^a-z0-9_ ]/gi, '')", sql, true},
		{"name.replace(/[^!-z]/g, '')", sql, true},
		{"name.replace(/[a-z0-9_]/gi, '')", sql, true},
		{"name.replace(/[^a-z0-9_]/gi, '$&')", sql, true},
		{"name.replace(/[^a-z0-9_]/gi, \"'\")", sql, true},
		{"name.replace(/[^a-z0-9_]/gi, (found) => found)", sql, true},
		{"name.replace(/[^\\w:]/g, '')", html, true},
		{"name.replace(/[^a-z0-9_]/gi, '') + name", sql, true},
		{"atob(name.replace(/[^a-z0-9]/gi, ''))", sql, true},
		{"Buffer.from(name.replace(/\\W/g, ''), 'base64').toString()", sql, true},
		{"clean(name)", sql, false},
		{"clean(name) + atob(clean(name))", sql, true},
		{"name.replace(/\\W/g, '')", model.SinkKindProtoKey, true},
		{"name.replace(/\\W/g, '')", model.SinkKindURL, true},
	} {
		project := testprogram.New(t, map[string]string{
			"main.ts": "import express from 'express';\nfunction clean(text: string) { return text.replace(/\\W/g, ''); }\nexpress().get('/', (req, res) => { const name = req.query.name as string; const value = " +
				test.value + "; sink(value); });",
			"sink.d.ts": "declare function sink(value: unknown): void; declare const Buffer: { from(text: string, encoding: string): { toString(): string } };",
		})
		trace := (*taintcall.CreateTaint(project.Program)).Trace(testprogram.SinkArgument(t, project.File(t, "main.ts"), "sink"), test.kind, nil)
		if (trace != nil) != test.traced {
			t.Errorf("%s as %s: traced %v, want %v", test.value, test.kind, trace != nil, test.traced)
		}
	}
}
