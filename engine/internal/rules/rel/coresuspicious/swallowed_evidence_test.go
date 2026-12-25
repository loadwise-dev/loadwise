package coresuspicious

import (
	"maps"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
)

// swallowedStates maps the line of each swallowed error to "confirmed", "contextual" or "plain".
func swallowedStates(t *testing.T, source string) map[int]string {
	t.Helper()
	project := testprogram.New(t, map[string]string{"load.ts": source})
	context := rule.NewContext(project.Engine.Scan, project.Engine, project.File(t, "load.ts"), "rel")
	states := map[int]string{}
	for _, finding := range CheckSwallowedErrors(context, "load.ts", nil) {
		state := "plain"
		reason, _ := finding.Get("contextualReason")
		if text, isText := reason.(string); isText && text != "" {
			state = "contextual"
		}
		if confidence, _ := finding.Get("confidence"); confidence == "confirmed" {
			state = "confirmed"
		}
		states[finding.Line()] = state
	}
	return states
}

func TestSwallowedErrorBeforeUnguardedUse(t *testing.T) {
	got := swallowedStates(t, `declare function read(path: string): any;
export function crashes() { let config; try { config = read("a") } catch (error) { console.error(error) } return config.name }
export function guarded() { let config; try { config = read("a") } catch (error) { console.error(error) } return config?.name }
export function checked() { let config; try { config = read("a") } catch (error) { console.error(error) } if (config) return config.name }
export function defaulted() { let config = {} as any; try { config = read("a") } catch (error) { console.error(error) } return config.name }
export function leaves(stop: any) { let config; try { config = read("a") } catch (error) { console.error(error) } if (stop) return 1; return config.name }
export function later() { let config: any; try { config = read("a") } catch (error) { console.error(error) } return () => config.name }
export function lists(raw: string) { let config; try { config = JSON.parse(raw) } catch (error) { console.error(error) } const extra: string[] = []; for (const key of Object.keys(config.names)) extra.push(key); return extra }
export function presets() { let config: any; config = { name: "a" }; try { config = read("a") } catch (error) { console.error(error) } return config.name }
`)
	want := map[int]string{2: "confirmed", 3: "plain", 4: "plain", 6: "plain", 7: "plain", 8: "confirmed", 9: "plain"}
	if !maps.Equal(got, want) {
		t.Errorf("states = %v, want %v", got, want)
	}
}

func TestParsedValueUseThatCannotFail(t *testing.T) {
	got := swallowedStates(t, `declare function check(value: any): any;
export function text(raw: string) { try { const value = decodeURIComponent(raw); if (value.startsWith("/")) return value } catch {} return "" }
export function link(raw: string) { try { const url = new URL(raw); return url.toString() } catch {} return raw }
export function narrowed(raw: string) { try { const name: unknown = JSON.parse(raw); if (typeof name === "string" && name.startsWith("a")) return name } catch {} return raw }
export function helper(raw: string) { try { const value = decodeURIComponent(raw); return check(value) } catch {} return "x" }
export function claimed(raw: string) { try { const name: string = JSON.parse(raw); return name.trim() } catch {} return "x" }
export function pattern(raw: string, rule: any) { try { const value = decodeURIComponent(raw); return value.startsWith(rule) } catch {} return "x" }
`)
	want := map[int]string{5: "contextual", 6: "contextual", 7: "contextual"}
	if !maps.Equal(got, want) {
		t.Errorf("states = %v, want %v", got, want)
	}
}

func TestLoggedParseReasonNeedsParseOnly(t *testing.T) {
	got := swallowedStates(t, `declare function run(command: string): Promise<string>; declare function save(): void; declare function use(value: any): void;
export function parses(raw: string) { let value; try { value = JSON.parse(raw) } catch (error) { console.error(error) } use(value) }
export async function runs() { let value; try { value = JSON.parse(await run("list")) } catch (error) { console.error(error) } use(value) }
export function saves(raw: string) { let value; try { save(); value = JSON.parse(raw) } catch (error) { console.error(error) } use(value) }
`)
	want := map[int]string{2: "contextual", 3: "plain", 4: "plain"}
	if !maps.Equal(got, want) {
		t.Errorf("states = %v, want %v", got, want)
	}
}
