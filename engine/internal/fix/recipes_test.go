package fix

import (
	"bytes"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
)

func manualFinding(id, rule, file string, line int) *jsv.Object {
	return jsv.NewObject(jsv.Member{Key: "id", Value: id}, jsv.Member{Key: "checker", Value: "maint"}, jsv.Member{Key: "ruleId", Value: rule},
		jsv.Member{Key: "file", Value: file}, jsv.Member{Key: "line", Value: float64(line)})
}

func TestRecipes(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("Node.js is not installed")
	}
	const header = "module.exports = { 'maint/some-rule': "
	for name, sample := range map[string]struct {
		recipe, file, source, expected, failure string
	}{
		"a replacement":        {recipe: header + "({ finding, source }) => { console.log('noise'); return [{ line: finding.line, before: source.split('\\r\\n')[1], after: 'new\\r\\nrow' }]; } }", expected: "new\nrow"},
		"left manual":          {recipe: header + "async () => null }"},
		"another rule":         {recipe: "module.exports = { 'maint/other-rule': () => { throw new Error('called'); } }"},
		"a recipe that throws": {recipe: header + "() => { throw new Error('no idea'); } }", failure: "Fix recipe maint/some-rule (#1): no idea"},
		"not an array":         {recipe: header + "() => 'x' }", failure: "Return a nonempty array of replacements"},
		"another key":          {recipe: header + "() => [{ line: 2, before: 'second', after: 'x', file: '../other.ts' }] }", failure: "accepts only line, before and after"},
		"a part of a line":     {recipe: header + "() => [{ line: 2, before: 'sec', after: 'x' }] }", failure: "matching complete source lines at a.ts:2"},
		"no replacements":      {recipe: header + "() => [] }", failure: "Return a nonempty array of replacements"},
		"nothing changes":      {recipe: header + "() => [{ line: 2, before: 'second', after: 'second' }] }", failure: "Fix recipe maint/some-rule"},
		"no text to replace":   {recipe: header + "() => [{ line: 2, before: '', after: 'x' }] }", failure: "Fix recipe maint/some-rule"},
		"line zero":            {recipe: header + "() => [{ line: 0, before: 'second', after: 'x' }] }", failure: "needs a positive line"},
		"a stale line":         {recipe: header + "() => [{ line: 1, before: 'second', after: 'x' }] }", failure: "matching complete source lines at a.ts:1"},
		"not a function":       {recipe: "module.exports = { 'maint/some-rule': 'text' }", failure: "Invalid fix recipe"},
		"a marked source":      {recipe: header + "({ source }) => source.startsWith('first') ? [{ line: 1, before: 'first', after: 'x' }] : null }", source: "\ufefffirst\r\nsecond\r\n", expected: "x"},
		"not UTF-8":            {recipe: header + "() => null }", source: "\xff", failure: "Invalid UTF-8"},
		"past the end":         {recipe: header + "() => [{ line: 9, before: 'second', after: 'x' }] }", failure: "matching complete source lines at a.ts:9"},
		"half a line number":   {recipe: header + "() => [{ line: 1.5, before: 'second', after: 'x' }] }", failure: "needs a positive line"},
		"a wrong key":          {recipe: "module.exports = { 'some-rule': () => null }", failure: `Invalid fix recipe "some-rule"`},
		"a wrong export":       {recipe: "module.exports = []", failure: "Export an object mapping"},
		"a file outside":       {recipe: header + "() => null }", file: "../outside.ts", failure: "Recipe target is outside the current project"},
		"not a .cjs file":      {failure: "explicitly named .cjs file"},
	} {
		t.Run(name, func(t *testing.T) {
			outer := realFolder(t)
			root := filepath.Join(outer, "project")
			source := sample.source
			if source == "" {
				source = "first\r\nsecond\r\n"
			}
			put(t, source, root, "a.ts")
			put(t, "first\nsecond\n", outer, "outside.ts")
			recipe := put(t, sample.recipe, outer, "recipe.cjs")
			if sample.recipe == "" {
				recipe = put(t, "", outer, "recipe.js")
			}
			file := sample.file
			if file == "" {
				file = "a.ts"
			}
			var stderr bytes.Buffer
			session := &Session{Cwd: root, Node: node, Stderr: &stderr}
			finding := manualFinding("1", "some-rule", file, 2)
			result, err := session.attachRecipe([]*jsv.Object{finding}, recipe, root)
			if sample.failure != "" {
				if err == nil || !strings.Contains(err.Error(), sample.failure) {
					t.Errorf("error %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			generated := result[0].Object("fix")
			if sample.expected == "" {
				if generated != nil {
					t.Errorf("fix %s", jsv.MustStringify(generated, 0))
				}
				return
			}
			if generated == nil || !NeedsReview(generated) || CandidateOf(result[0]).Changes[0].After != sample.expected || finding.Object("fix") != nil {
				t.Errorf("result %s", jsv.MustStringify(result[0], 0))
			}
			if strings.Contains(sample.recipe, "noise") != strings.Contains(stderr.String(), "noise") {
				t.Errorf("stderr %q", stderr.String())
			}
		})
	}
}

func TestRecipesLeaveOtherFindingsAlone(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("Node.js is not installed")
	}
	root := realFolder(t)
	put(t, "first\nsecond\n", root, "a.ts")
	recipe := put(t, "module.exports = { 'maint/some-rule': ({ finding }) => { finding.file = 'other.ts'; return finding.id === '1' ? [{ line: 1, before: 'first', after: 'x' }] : null; } }", root, "recipe.cjs")
	otherChecker, fixed := manualFinding("3", "some-rule", "a.ts", 1), fixOf("4", replace("a.ts", 2, "second", "own"))
	otherChecker.Set("checker", "sec")
	fixed.Set("checker", "maint")
	fixed.Set("ruleId", "some-rule")
	given := []*jsv.Object{manualFinding("1", "some-rule", "a.ts", 1), manualFinding("2", "some-rule", "a.ts", 1), otherChecker, fixed}
	result, err := (&Session{Cwd: root, Node: node, Stderr: &bytes.Buffer{}}).attachRecipe(given, recipe, root)
	if err != nil {
		t.Fatal(err)
	}
	if change := CandidateOf(result[0]).Changes[0]; change != replace("a.ts", 1, "first", "x") || given[0].Str("file") != "a.ts" {
		t.Errorf("change %+v", change)
	}
	for index := 1; index < len(given); index++ {
		if jsv.MustStringify(result[index], 0) != jsv.MustStringify(given[index], 0) {
			t.Errorf("changed %s", jsv.MustStringify(result[index], 0))
		}
	}
}

func TestPrivateTypes(t *testing.T) {
	finding := func(id, name string, line int) *jsv.Object {
		found := manualFinding(id, "unused-export", "a.ts", line)
		found.Set("suggestedRecipe", privateTypesRecipe)
		found.Set("exportName", name)
		return found
	}
	// Another file's declaration needs the name of Data, an interface, so only Options can become private.
	const source = "export interface Data { value: string }\nexport type Options = { mode: string };\nexport function read(): Data { return { value: '' }; }\nexport function consume(options: Options): string { return options.mode; }\n"
	const caller = "import { read, consume } from './a';\nexport class Api { result() { return read(); } }\nconsume({ mode: 'safe' });\n"
	for name, sample := range map[string]struct {
		manifest, source, fixed, note string
		references                    bool
	}{
		"only the type no other file names": {manifest: `{"private":true}`, source: source, fixed: "options"},
		"a marked manifest":                 {manifest: "\ufeff" + `{"private":true}`, source: source, fixed: "options"},
		"a package with exports":            {manifest: `{"private":true,"exports":"./a.ts"}`, source: source, note: "requires a private single application"},
		"project references":                {manifest: `{"private":true}`, references: true, source: source, note: "requires a private single application"},
		"a published package":               {manifest: `{"name":"x"}`, source: source, note: "requires a private single application"},
		"an application with errors":        {manifest: `{"private":true}`, source: source + "const wrong: number = 'x';\n", note: "baseline TypeScript check returned TS2322"},
	} {
		t.Run(name, func(t *testing.T) {
			root := project(t, map[string]string{"package.json": sample.manifest, "a.ts": sample.source, "b.ts": caller})
			put(t, `{"compilerOptions":{"strict":true,"declaration":true,"types":[],"target":"es2022","module":"esnext","moduleResolution":"bundler"},"include":["**/*.ts"]}`, root, "tsconfig.json")
			if sample.references {
				put(t, `{"files":[],"references":[{"path":"./tsconfig.app.json"}]}`, root, "tsconfig.json")
				put(t, "{}", root, "tsconfig.app.json")
			}
			var stderr bytes.Buffer
			session := &Session{Cwd: root, Stderr: &stderr}
			result, err := session.attachPrivateTypes([]*jsv.Object{finding("data", "Data", 1), finding("options", "Options", 2)}, root)
			if err != nil {
				t.Fatal(err)
			}
			var fixed []*jsv.Object
			for _, found := range result {
				if found.Object("fix") != nil {
					fixed = append(fixed, found)
				}
			}
			if ids(fixed) != sample.fixed || !strings.Contains(stderr.String(), sample.note) {
				t.Errorf("fixed %q, stderr %q", ids(fixed), stderr.String())
			}
		})
	}
}
