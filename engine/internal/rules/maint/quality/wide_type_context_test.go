package quality

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/maintanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func TestEmptyObjectTypeWithComments(test *testing.T) {
	files := vfstest.FromMap(map[string]string{"/project/package.json": "{}"}, true)
	for source, expected := range map[string]int{
		"export interface Config { field: {} }":                                   1,
		"export interface Config { field: { /* placeholder */ } }":                1,
		"export const read = (value: { // input\n }) => value;":                   1,
		"export interface Config { field: {\uFEFF/* first */ // second\u2028 } }": 1,
		"export interface Config { field: { /* note */ name: string } }":          0,
		"export type Config = { /* reserved shape */ };":                          0,
		"export type Config = string & { /* brand */ };":                          0,
		"export type Config<T extends { /* non-null */ }> = T;":                   0,
	} {
		file := parseTypeScript(source, "/project/src/types.ts")
		findings := CheckTypeSafetyHygieneWithChecker(files, file, "src/types.ts", nil)
		if len(findings) != expected || (expected > 0 && findings[0].RuleID() != "unsafe-wide-type") {
			test.Errorf("%s: got %d findings, want %d unsafe-wide-type findings", source, len(findings), expected)
		}
	}
}

func TestEmptyObjectContexts(t *testing.T) {
	const defaults = "import type { Defu as Merge } from 'defu';\n"
	const option = "export interface Options {\n"
	const marker = "// Pass {} as a placeholder\n"
	files := vfstest.FromMap(map[string]string{"/project/package.json": "{}"}, true)
	for source, contextual := range map[string]bool{
		"import { type Defu } from 'defu'; export type Config = Defu<Input, [{}, Other]>;":          true,
		defaults + "export type Config<Merge> = Merge<Settings, [{}, Other]>;":                      false,
		option + marker + "/* TODO remove */ flag?: {} }":                                           false,
		"export type Args<T> = {} extends Request<T> ? [input?: T] : [input: T];":                   true,
		"export type Args<T> = ({} extends T ? 1 : 2) | [value: {}];":                               false,
		"export type Args<T> = {} extends T ? [callback: Function] : never;":                        false,
		"export type Params = [input: {}];":                                                         false,
		defaults + "export type Config = Merge<Settings, [{}, { port: number }]>;":                  true,
		defaults + "export type Config = Merge<[{}, Other], [Settings]>;":                           false,
		defaults + "export type Config = Merge<Settings, [{ field: {} }]>;":                         false,
		"import type { Defu } from './other'; export type Config = Defu<Settings, [{}, Defaults]>;": false,
		"export type Config = Promise<[{}, Defaults]>;":                                             false,
		option + "// Set {} for now, more fields may follow\n flag?: {} }":                          true,
		option + marker + " enabled?: {} }":                                                         true,
		option + marker + " query: {} }":                                                            false,
		option + marker + " callback?: Function }":                                                  false,
		option + " flag?: {} }":                                                                     false,
		option + "// Never pass {} as a placeholder\n flag?: {} }":                                  false,
		option + marker + "// Actual options supplied by caller\n flag?: {} }":                      false,
		option + marker + "\n flag?: {} }":                                                          false,
	} {
		file := parseTypeScript(source, "/project/src/types.ts")
		findings := checkEscapeCandidates(files, maintanalysis.ReadSource(file), "src/types.ts")
		if len(findings) != 1 || findings[0].RuleID() != "unsafe-wide-type" {
			t.Errorf("%s: expected one unsafe-wide-type finding, got %v", source, findings)
			continue
		}
		if reason := findings[0].String("contextualReason"); (reason != "") != contextual {
			t.Errorf("%s: reason %q, want contextual=%v", source, reason, contextual)
		}
	}
}

func TestEmptyPropsOfATypeArgumentStayVisible(t *testing.T) {
	files := vfstest.FromMap(map[string]string{"/project/package.json": "{}"}, true)
	source := parseTypeScript("export type Card = React.FC<{ header: {}; footer: {} }>;", "/project/src/types.ts")
	findings := checkEscapeCandidates(files, maintanalysis.ReadSource(source), "src/types.ts")
	if len(findings) != 2 {
		t.Fatalf("expected two unsafe-wide-type findings, got %v", findings)
	}
	for _, finding := range findings {
		if reason := finding.String("contextualReason"); reason != "" {
			t.Errorf("line %d is hidden: %s", finding.Line(), reason)
		}
	}
}
