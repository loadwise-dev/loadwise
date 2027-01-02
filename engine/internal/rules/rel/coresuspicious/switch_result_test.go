package coresuspicious

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/evidence"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
)

func TestMissingProducedLiteralLeavesResultUnset(t *testing.T) {
	const producer = `export function format(): "csv" | "pdf" {
  const name = getFormat();
  switch (name) {
    case "text": return "csv";
    case "print": return "pdf";
  }
  throw new Error();
}`
	const consumer = `import { format as selected } from "./source";
export async function exportFile() {
  const kind = selected();
  let payload: any;
  switch (kind) {
    case "csv": payload = table(); break;
  }
  const output = await emit("file", payload);
  return output;
}`
	for _, example := range []struct {
		name, from, to string
		confirmed      bool
	}{
		{"explicit producer case", "", "", true},
		{"unconditional return", "const name = getFormat();", "return \"pdf\";", true},
		{"type only", "return \"pdf\";", "return \"csv\";", false},
		{"guarded producer", "return \"pdf\";", "if (enabled) return \"pdf\";", false},
		{"constant selector", "getFormat()", "\"text\"", false},
		{"factory fallback", `format(): "csv" | "pdf" {
  const name = getFormat();`, `format(name?: string): "csv" | "pdf" {
  name = name ?? getFormat();`, true},
		{"literal fallback", `format(): "csv" | "pdf" {
  const name = getFormat();`, `format(name?: string): "csv" | "pdf" {
  name = name ?? "text";`, false},
		{"default selector", `format(): "csv" | "pdf" {
  const name = getFormat();`, `format(name: string = "text"): "csv" | "pdf" {`, false},
		{"conditional call", "selected()", "enabled ? selected() : 'csv'", false},
		{"supplied selector", "selected()", "selected('text')", false},
		{"initialized", "let payload: any;", "let payload: any = empty;", false},
		{"fallback", "payload);", "payload ?? empty);", false},
		{"optional consumer", "emit(", "emit?.(", false},
		{"conditional consumer", "await emit", "enabled && await emit", false},
		{"guarded read", "const output", "if (!payload) return; const output", false},
		{"other value", "payload);", "other);", false},
	} {
		t.Run(example.name, func(t *testing.T) {
			replace := func(text string) string { return strings.Replace(text, example.from, example.to, 1) }
			project := testprogram.New(t, map[string]string{"source.ts": replace(producer), "export.ts": replace(consumer)})
			context := rule.NewContext(project.Engine.Scan, project.Engine, project.File(t, "export.ts"), "rel")
			findings := CheckSwitchExhaustive(context, "export.ts")
			if len(findings) > 1 {
				t.Fatalf("unexpected findings: %d", len(findings))
			}
			confirmed := len(findings) == 1 && findings[0].String("confidence") == "confirmed"
			if confirmed != example.confirmed || confirmed && (evidence.UnsetSwitchResult == "" ||
				findings[0].String("confidenceReason") != evidence.UnsetSwitchResult) {
				t.Errorf("got %d findings, confirmed=%v, want confirmed=%v", len(findings), confirmed, example.confirmed)
			}
		})
	}
}
