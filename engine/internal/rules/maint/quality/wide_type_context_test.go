package quality

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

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
		findings := checkEscapeCandidates(files, file, "src/types.ts")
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
	findings := checkEscapeCandidates(files, source, "src/types.ts")
	if len(findings) != 2 {
		t.Fatalf("expected two unsafe-wide-type findings, got %v", findings)
	}
	for _, finding := range findings {
		if reason := finding.String("contextualReason"); reason != "" {
			t.Errorf("line %d is hidden: %s", finding.Line(), reason)
		}
	}
}
