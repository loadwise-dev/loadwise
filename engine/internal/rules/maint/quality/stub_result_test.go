package quality

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/maintanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func TestExplicitAnyStubResult(t *testing.T) {
	tests := []struct {
		name       string
		source     string
		contextual bool
	}{
		{"null stubs", `export class Adapter extends Base<Row> {
			async connect(): Promise<any> { return null }
			async commit(): Promise<any> { return null }
		}`, true},
		{"throwing stubs", `export class Proxy implements Client {
			async connect(_id: string): Promise<any> { throw new Error("unsupported") }
			async close(): Promise<any> { throw new Error("unsupported") }
		}`, true},
		{"explicit override", `export class Adapter extends Base { override close(): any { throw new Error("unsupported") } }`, true},
		{"property-only contract", `interface Named { name: string }
			export class Client implements Named { name = "x"; first(): any { return null } second(): any { return null } }`, false},
		{"unrelated contract methods", `export class Client implements Named {
				name() { return "x" }
				first(): any { return null }
				second(): any { return null }
			}
			interface Named { name(): string }`, false},
		{"local base properties", `class Base { name = "x" }
			export class Client extends Base { first(): any { return null } second(): any { return null } }`, false},
		{"type literal properties", `type Named = { name: string }
			export class Client implements Named { name = "x"; first(): any { return null } second(): any { return null } }`, false},
		{"matching local contracts", `interface Reader { first(): unknown }
			interface Writer { second(): unknown }
			export class Client implements Reader, Writer { first(): any { return null } second(): any { return null } }`, true},
		{"no heritage", `export class Adapter { a(): any { return null } b(): any { return null } }`, false},
		{"unrelated method", `export class Adapter extends Base { load(): any { return null } }`, false},
		{"unrelated neighbors", `export class Adapter implements Client { a(): any { return null } b(): any { throw new Error("no") } }`, false},
		{"actual result", `export class Adapter extends Base { override load(): any { return getValue() } }`, false},
		{"parameter", `export class Adapter extends Base { override close(id: any): any { return null } }`, false},
		{"parameter only", `export class Adapter extends Base { override close(id: any): null { return null } }`, false},
		{"argument flows to call", `export class Adapter extends Base { override close(id: any): any { return fetch(id) } }`, false},
		{"call", `export class Adapter extends Base { override close(): any { log(); return null } }`, false},
		{"error argument", `export class Adapter extends Base { override close(): any { throw new Error(message()) } }`, false},
		{"nested any", `export class Adapter extends Base { override close(): Promise<any[]> { throw new Error("closed") } }`, false},
		{"static", `export class Adapter extends Base { static override load(): any { return null } }`, false},
		{"interface", `export interface Adapter { close(): Promise<any> }`, false},
	}
	fileSystem := vfstest.FromMap(map[string]any{"/project/package.json": "{}"}, true)
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			file := parseTypeScript(test.source, "/project/src/client.ts")
			findings := checkEscapeCandidates(fileSystem, maintanalysis.ReadSource(file), "src/client.ts")
			if len(findings) == 0 {
				t.Fatal("missing explicit-any finding")
			}
			for _, finding := range findings {
				if finding.RuleID() != "explicit-any" || (finding.String("contextualReason") != "") != test.contextual {
					t.Errorf("line %d: %s reason %q, want contextual %v", finding.Line(), finding.RuleID(), finding.String("contextualReason"), test.contextual)
				}
			}
		})
	}
}

func TestExplicitAnyPartialStubContract(t *testing.T) {
	file := parseTypeScript(`interface Reader { first(): unknown }
		export class Client implements Reader {
			first(): any { return null }
			second(): any { return null }
		}`, "/project/src/client.ts")
	fileSystem := vfstest.FromMap(map[string]any{"/project/package.json": "{}"}, true)
	findings := checkEscapeCandidates(fileSystem, maintanalysis.ReadSource(file), "src/client.ts")
	if len(findings) != 2 || findings[0].String("contextualReason") != stubResultReason || findings[1].String("contextualReason") != "" {
		t.Fatal("only the method declared by Reader should be contextual")
	}
}

func TestExplicitAnyAmongStubs(t *testing.T) {
	file := parseTypeScript(`export class Adapter implements Client {
		async connect(): Promise<any> { return null }
		async commit(): Promise<any> { return null }
		async fetch(): Promise<any> { return response as any }
		async save(item: any): Promise<any> { return null }
	}`, "/project/src/client.ts")
	fileSystem := vfstest.FromMap(map[string]any{"/project/package.json": "{}"}, true)
	findings := checkEscapeCandidates(fileSystem, maintanalysis.ReadSource(file), "src/client.ts")
	want := []string{stubResultReason, stubResultReason, "", localReason, ""}
	if len(findings) != len(want) {
		t.Fatalf("got %d findings, want %d", len(findings), len(want))
	}
	for index, finding := range findings {
		if reason := finding.String("contextualReason"); reason != want[index] {
			t.Errorf("line %d: reason %q, want %q", finding.Line(), reason, want[index])
		}
	}
}
