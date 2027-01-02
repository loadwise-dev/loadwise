package quality

import (
	"strconv"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/maintanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func TestTableThatCompletesAnImportedOne(t *testing.T) {
	var entries strings.Builder
	for index := range DefaultLimits.LargeModuleLines {
		entries.WriteString("key" + strconv.Itoa(index) + ": 'value',\n")
	}
	const english = "import {en} from './en'; export const es = {...en,\n"
	fileSystem := vfstest.FromMap(map[string]any{"/project/package.json": "{}"}, true)
	for source, contextual := range map[string]bool{
		english + entries.String() + "}":                                  true,
		english + entries.String() + "title: format(locale)}":             false,
		"export const es = {...globalThis.en,\n" + entries.String() + "}": false,
	} {
		findings := CheckSizeLimits(fileSystem, parseTypeScript(source, "/project/src/es.ts"), "src/es.ts", nil, nil)
		if len(findings) != 1 || (findings[0].String("contextualReason") != "") != contextual {
			t.Errorf("findings %v, want contextual %v", findings, contextual)
		}
	}
}

func TestStrayConsoleJSONRecords(t *testing.T) {
	for code, contextual := range map[string]bool{
		"console.log(JSON.stringify({event: 'upload', id}));":          true,
		"console.error(JSON.stringify({msg: 'exit', id}));":            true,
		"console.log(JSON.stringify({timestamp: now(), ...e}));":       true,
		"console.log(JSON.stringify({result: data}));":                 false,
		"console.log(JSON.stringify({type: user.type}));":              false,
		"console.log(JSON.stringify({origin: base}));":                 false,
		"console.log(JSON.stringify({user}));":                         false,
		"console.log(JSON.stringify(result));":                         false,
		"console.log(JSON.stringify({origin: base}, null, 2));":        false,
		"console.log('state', JSON.stringify({origin: base}));":        false,
		"const JSON = fake; console.log(JSON.stringify({type: 'a'}));": false,
	} {
		files := vfstest.FromMap(map[string]string{"/repo/package.json": "{}", "/repo/src/app.ts": code}, true)
		got := CheckStrayConsole(files, parseTypeScript("import 'node:path'; "+code, "/repo/src/app.ts"), "src/app.ts", ConsolePolicy{})
		if len(got) != 1 || (got[0].String("contextualReason") == jsonRecordReason) != contextual {
			t.Errorf("%s: got %v, want contextual=%v", code, got, contextual)
		}
	}
}

func TestTsconfigNamingOnlyMissingFiles(t *testing.T) {
	const options = `"compilerOptions":{"strict":false}`
	for config, contextual := range map[string]bool{
		`{` + options + `,"include":["vite.config.ts"]}`:                   true,
		`{` + options + `,"files":["gone.ts"],"include":["absent.ts"]}`:    true,
		`{` + options + `,"include":["vite.config.ts","vite.config.mts"]}`: false,
		`{` + options + `,"include":["generated/**/*"]}`:                   false,
		`{` + options + `,"include":["generated"]}`:                        false,
		`{"extends":"./base.json",` + options + `,"include":["gone.ts"]}`:  false,
	} {
		files := vfstest.FromMap(map[string]string{"/repo/base.json": `{"files":["vite.config.mts"]}`, "/repo/tsconfig.node.json": config, "/repo/vite.config.mts": "export default {}"}, true)
		findings := CheckTsconfigStrictness(files, "/repo", []string{"tsconfig.node.json"})
		if len(findings) != 1 || (findings[0].String("contextualReason") != "") != contextual {
			t.Errorf("%s: got %v, want contextual=%v", config, findings, contextual)
		}
	}
}

func TestMissingInputsWithParentConfig(t *testing.T) {
	const config = `{"extends":"../base.json","compilerOptions":{"strict":false},"include":["src/worker.ts"]}`
	const base = `{"include":["bin/*.mts"]}`
	for _, sample := range []struct {
		name, parent, child string
		contextual          bool
	}{
		{"overridden include", base, config, true},
		{"present source", base, strings.Replace(config, "worker.ts", "main.ts", 1), false},
		{"inherited files", `{"files":["bin/main.mts"]}`, config, false},
		{"inherited include", base, strings.Replace(config, "include", "files", 1), false},
		{"unresolved parent", base, strings.Replace(config, "../base.json", "other", 1), false},
		{"nested parent", `{"extends":"./other.json"}`, config, false},
	} {
		files := vfstest.FromMap(map[string]string{
			"/repo/base.json":         sample.parent,
			"/repo/bin/main.mts":      "export {}",
			"/repo/app/src/main.ts":   "export {}",
			"/repo/app/tsconfig.json": sample.child,
		}, true)
		findings := CheckTsconfigStrictness(files, "/repo", []string{"app/tsconfig.json"})
		if len(findings) != 1 || (findings[0].String("contextualReason") != "") != sample.contextual {
			t.Errorf("%s: got %v, want contextual=%v", sample.name, findings, sample.contextual)
		}
	}
}

func TestExcludedMembersTypeNothing(t *testing.T) {
	for source, want := range map[string]int{
		"export type Entry = Exclude<Input, string | Function>;": 0,
		"export type Entry = Exclude<Function, string>;":         1,
		"export type Entry = Extract<Input, Function>;":          1,
		"export type Entry = Array<Function>;":                   1,
	} {
		file := parseTypeScript(source, "/project/src/entry.ts")
		if got := checkEscapeCandidates(vfstest.FromMap(map[string]any{}, true), maintanalysis.ReadSource(file), "src/entry.ts"); len(got) != want {
			t.Errorf("%s: got %d findings, want %d", source, len(got), want)
		}
	}
}
