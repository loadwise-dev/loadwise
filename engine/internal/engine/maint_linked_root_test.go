package engine

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/protocol"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

// A project opened through a link proves the same exercise variants as the folder it points to.
func TestExerciseVariantsAreContextualThroughALinkedRoot(t *testing.T) {
	const variant = "export function recommendation(value: number[]) {\n" +
		"  const relevant = value.filter((item) => item > 20);\n" +
		"  const sorted = relevant.sort((first, second) => first - second);\n" +
		"  const score = sorted.reduce((total, item) => total + item, 0);\n" +
		"  if (score < 200) return { score, qualified: false };\n  return { score, qualified: true };\n}"
	project := map[string]string{
		"package.json":                                 `{"private":true}`,
		"tsconfig.json":                                `{"exclude":["assets/code-exercises/**"]}`,
		"routes/selection.ts":                          variant,
		"assets/code-exercises/selection_1.ts":         variant,
		"assets/code-exercises/selection_2_correct.ts": variant,
		"assets/code-exercises/selection.info.yml":     "fixes:\n  - id: 1\n    explanation: First\n  - id: 2\n    explanation: Second\n",
		"routes/exercise-texts.ts": "import fs from 'node:fs';\nconst directory = 'assets/code-exercises';\n" +
			"export function exerciseTexts() {\n  const names = fs.readdirSync(directory);\n  const texts: string[] = [];\n" +
			"  for (const name of names) {\n    if (name.startsWith('selection_')) {\n" +
			"      texts.push(fs.readFileSync(`${directory}/${name}`).toString());\n    }\n  }\n  return texts;\n}\n" +
			"export function exerciseMetadata(name: string) {\n" +
			"  return fs.readFileSync('./assets/code-exercises/' + name + '.info.yml', 'utf8');\n}\n",
		"routes/use-exercise-texts.ts": "import { exerciseTexts } from './exercise-texts'; export const texts = exerciseTexts();",
	}
	files := map[string]any{"/work/linked": vfstest.Symlink("/project")}
	for name, text := range project {
		files["/project/"+name] = text
	}
	for _, root := range []string{"/project", "/work/linked"} {
		fileSystem := &kindFS{scanFS: newScanFS(vfstest.FromMap(files, true))}
		program := &rule.Program{Scan: &rule.Scan{FS: fileSystem, CurrentDirectory: root}, FS: fileSystem}
		fileSystem.program = program
		// Without a client listing the scan walks the tree itself, so no git is needed on the in-memory tree.
		request := protocol.MaintRequest{Root: root}
		request.Policy.Limits.LargeClassMembers = 30
		request.Policy.Limits.LargeModuleLines = 600
		request.Policy.Limits.LongParameterCount = 5
		result, err := scanMaint(program, request)
		if err != nil {
			t.Fatal(err)
		}
		reason := ""
		for _, finding := range result.Findings {
			if finding.RuleID() == "duplicate-implementation" {
				reason = finding.String("contextualReason")
			}
		}
		if !strings.Contains(reason, "exercise variants") {
			t.Errorf("%s: reason %q", root, reason)
		}
	}
}
