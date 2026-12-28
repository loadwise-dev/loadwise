package engine

import (
	"encoding/json"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
)

func TestRegisteredDirectKeepsNonTypeScriptCompilerMetadata(t *testing.T) {
	golden := &fixtureGolden{
		Checker: "a11y",
		Entry:   "templateDocument + checkMarkup",
		Root:    "/lw/project",
		Target:  "component.vue",
		Files:   map[string]string{"component.vue": "<img>"},
		Compiler: map[string]json.RawMessage{
			"dialect": json.RawMessage(`"vue"`),
			"start":   json.RawMessage("2"),
			"end":     json.RawMessage("7"),
		},
	}
	layout := newFixtureLayout(golden)
	var seen *rule.DirectCall
	findings, err := replayRegisteredDirect(golden, layout, &rule.Direct{
		Run: func(call *rule.DirectCall) ([]*rule.Finding, error) {
			seen = call
			return nil, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(findings) != 0 {
		t.Fatalf("unexpected findings %v", findings)
	}
	if seen == nil {
		t.Fatal("the direct callback was not called")
	}
	if seen.Context != nil {
		t.Fatal("a markup target must not build a TypeScript context")
	}
	if string(seen.Compiler["dialect"]) != `"vue"` || string(seen.Compiler["start"]) != "2" || string(seen.Compiler["end"]) != "7" {
		t.Fatalf("compiler metadata = %v", seen.Compiler)
	}
}

func TestRegisteredDirectKeepsOriginalTargetAndRoot(t *testing.T) {
	golden := &fixtureGolden{
		Checker: "perf",
		Entry:   "checkSchemaFile",
		Root:    "/lw/project",
		Cwd:     "/lw/checkout",
		Target:  "prisma/schema.prisma",
		Files:   map[string]string{"prisma/schema.prisma": `datasource db { provider = "postgresql" }`},
	}
	layout := newFixtureLayout(golden)
	var seen *rule.DirectCall
	_, err := replayRegisteredDirect(golden, layout, &rule.Direct{
		Run: func(call *rule.DirectCall) ([]*rule.Finding, error) {
			seen = call
			return nil, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if seen == nil {
		t.Fatal("the direct callback was not called")
	}
	if seen.OriginalTarget != golden.Target {
		t.Errorf("OriginalTarget = %q, want %q", seen.OriginalTarget, golden.Target)
	}
	if seen.Root != layout.root {
		t.Errorf("Root = %q, want %q", seen.Root, layout.root)
	}
	if seen.Scan.CurrentDirectory != layout.cwd {
		t.Errorf("CurrentDirectory = %q, want %q", seen.Scan.CurrentDirectory, layout.cwd)
	}
	if seen.Root == seen.Scan.CurrentDirectory {
		t.Errorf("Root followed the working directory %q", seen.Scan.CurrentDirectory)
	}
	if want := layout.absolute(golden.Target); seen.Target != want {
		t.Errorf("Target = %q, want %q", seen.Target, want)
	}
}

func TestRegisteredDirectReportsStandaloneTypeScriptRaw(t *testing.T) {
	golden := &fixtureGolden{
		Checker: "perf",
		Entry:   "checkStandalone",
		Root:    "/lw/project",
		Target:  "main.ts",
		Files:   map[string]string{"main.ts": "const value = 1;\n"},
		Policy:  map[string]json.RawMessage{"hasChecker": json.RawMessage("false")},
	}
	layout := newFixtureLayout(golden)
	findings, err := replayRegisteredDirect(golden, layout, &rule.Direct{
		Run: func(call *rule.DirectCall) ([]*rule.Finding, error) {
			if call.Context == nil {
				t.Fatal("standalone TypeScript target has no context")
			}
			if call.Program != nil || call.Context.Program != nil {
				t.Fatal("standalone TypeScript replay built a program")
			}
			if call.Context.Reporter == nil {
				t.Fatal("standalone TypeScript context has no reporter")
			}
			call.Context.Report(call.Context.File.Statements.Nodes[0], "test-rule", "reported", "because", nil)
			return call.Context.Findings(), nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(findings) != 1 {
		t.Fatalf("findings = %v", findings)
	}
	finding := findings[0]
	if finding.File() != layout.absolute(golden.Target) || finding.Line() != 1 || finding.Column() != 1 {
		t.Errorf("position %s:%d:%d", finding.File(), finding.Line(), finding.Column())
	}
	if finding.RuleID() != "test-rule" || finding.String("message") != "reported" {
		t.Errorf("finding %s %s", finding.RuleID(), finding.String("message"))
	}
	if reason, ok := finding.Get("contextualReason"); !ok || reason != "because" {
		t.Errorf("contextualReason = %v", reason)
	}
	if _, ok := finding.Get("hotPath"); ok {
		t.Fatal("raw report attached analyzer fields")
	}
}
