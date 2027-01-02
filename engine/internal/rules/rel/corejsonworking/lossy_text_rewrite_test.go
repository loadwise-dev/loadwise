package corejsonworking

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
)

func TestLossyRewriteFileOptions(t *testing.T) {
	const literal = "readFileSync(path, 'utf8')"
	const options = "readFileSync(path, { encoding: 'UTF-8' })"
	for _, example := range []struct {
		name, read, write string
		want              int
	}{
		{"read options", options, "", 1},
		{"write options", literal, ", { 'encoding': 'utf8' }", 1},
		{"both options", options, ", { encoding: 'utf-8' }", 1},
		{"other encoding", "readFileSync(path, { encoding: 'latin1' })", "", 0},
		{"dynamic encoding", "readFileSync(path, { encoding: codec })", "", 0},
		{"overridden read", "readFileSync(path, { encoding: 'utf8', ...opts })", "", 0},
		{"append", literal, ", { encoding: 'utf8', flag: 'a' }", 0},
		{"unknown flags", literal, ", { ...opts, encoding: 'utf8' }", 0},
		{"conflicting write", literal, ", { encoding: 'utf8', encoding: 'latin1' }", 0},
		{"buffer conversion takes a string", "readFileSync(path).toString({ encoding: 'utf8' })", "", 0},
	} {
		t.Run(example.name, func(t *testing.T) {
			source := `import { readFileSync, writeFileSync } from 'node:fs';
export function edit(path: string, codec: string, opts: object) {
  const text = ` + example.read + `;
  writeFileSync(path, text.replace('a', 'b')` + example.write + `);
}`
			project := testprogram.New(t, map[string]string{"edit.ts": source})
			context := rule.NewContext(project.Engine.Scan, project.Engine, project.File(t, "edit.ts"), "rel")
			if got := len(CheckLossyTextRewrite(context, "edit.ts")); got != example.want {
				t.Errorf("got %d findings, want %d", got, example.want)
			}
		})
	}
}
