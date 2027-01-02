package requestnode

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
)

func TestEscapedCallerCompleteness(t *testing.T) {
	project := testprogram.New(t, map[string]string{
		"service.ts": `
			export function loadRows(id: number) {}
			export function readRows(id: number) {}
			export function listRows(id: number) {}
			export function skipRows(id: number) {}
		`,
		"controller.ts": `
			import {loadRows, readRows, listRows} from "./service";
			\u006coadRows(1);
			(re\u{61}dRows!)(2);
			listRows(3);
			const label = "\u006cistRows()";
			// \u0073kipRows(4)
		`,
		"ordinary.ts": `import {readRows} from "./service"; readRows(5);`,
		"labels.ts": `
			export const labels = { \u006cistRows: "List", \u0073kipRows: "Skip" };
			export function display(\u006cistRows: string, \u0073kipRows: string) {}
		`,
	})
	file := project.File(t, "service.ts")
	context := rule.NewContext(project.Engine.Scan, project.Engine, file, "performance")
	for index, sample := range []struct {
		complete bool
		count    int
	}{
		{false, 0},
		{false, 0},
		{true, 1},
		{true, 0},
	} {
		target := file.Statements.Nodes[index]
		calls, complete := AllProjectCallers(context, target)
		if complete != sample.complete || len(calls) != sample.count {
			t.Errorf("%s: calls=%d complete=%t", target.Name().Text(), len(calls), complete)
		}
	}
	if got := CallersOf(context, file.Statements.Nodes[1]); len(got) != 1 || got[0].Arguments()[0].Text() != "5" {
		t.Error("lost the ordinary caller while guarding exhaustive counts")
	}
}

func TestEscapedCallerInSiblingSource(t *testing.T) {
	project := testprogram.New(t, map[string]string{"service.ts": "export function loadRows() {}"})
	file := project.File(t, "service.ts")
	context := rule.NewContext(project.Engine.Scan, project.Engine, file, "performance")
	siblingConfigsCache.InProgram(context.Program, func() []SiblingConfigEntry {
		return []SiblingConfigEntry{{Files: []siblingFileRecord{
			{FileName: "/other/controller.ts", Text: `import {loadRows} from "../service"; lo\u0061dRows();`},
		}}}
	})
	if !mayBeRenamed(context, file.Statements.Nodes[0]) {
		t.Error("escaped sibling caller was missed")
	}
}

func TestEscapedCallerReferenceRoles(t *testing.T) {
	for _, sample := range []struct {
		text string
		want bool
	}{
		{`const labels = { \u006coadRows: "Load" };`, false},
		{`const actions = { run: \u006coadRows };`, true},
		{`const actions = { \u006coadRows };`, true},
		{`const actions = { [\u006coadRows]: run };`, true},
		{`const { \u006coadRows: run } = service;`, true},
		{`({ \u006coadRows: run } = service);`, true},
		{`({ actions: { \u006coadRows: run } } = service);`, true},
		{`({ \u006coadRows = fallback } = service);`, true},
		{`function display(\u006coadRows: string) {}`, false},
		{`function display(run = \u006coadRows) {}`, true},
		{`function display({ \u006coadRows: run }) {}`, true},
		{`function display(\u006coadRows: Function) { \u006coadRows(); }`, true},
		{`class Service { constructor(public \u006coadRows: Function) {} }`, true},
	} {
		names := make(map[string]bool)
		collectEscapedNames(graphFile(sample.text), names)
		if got := names["loadRows"]; got != sample.want {
			t.Errorf("escaped caller candidate in %q = %t, want %t", sample.text, got, sample.want)
		}
	}
}
