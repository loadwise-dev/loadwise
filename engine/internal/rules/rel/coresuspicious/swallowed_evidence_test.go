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

func TestSwallowedCacheDecodeFallsBackToSource(t *testing.T) {
	got := swallowedStates(t, `import { isPast as expired } from "date-fns";
declare const cache: any, logger: any, key: string, input: string;
async function cached(useCache: boolean) {
  if (useCache) {
    try {
      const raw = await cache.get(key);
      if (raw) {
        const {value, expiry} = JSON.parse(raw);
        logger.debug("cache hit");
        if (expired(new Date(expiry))) refreshCache();
        return value;
      }
    } catch {}
  }
  return refreshCache();
}
async function write() { try { const raw = await cache.get(key); save(JSON.parse(raw)); return raw } catch {} return load() }
async function unrelated() { try { const raw = await cache.get(key); return JSON.parse(input) } catch {} return load() }
async function shadow(JSON: any) { try { const raw = await cache.get(key); return JSON.parse(raw) } catch {} return load() }
async function custom(expired: any) { try { const raw = await cache.get(key); return expired(JSON.parse(raw)) } catch {} return load() }
async function unrelatedWork() { try { const raw = await cache.get(key); return JSON.parse(raw) } catch {} save() }
async function construct() { try { const raw = await cache.get(key); return new Store(JSON.parse(raw)) } catch {} return load() }
async function persist() { try { const raw = await cache.get(key); await cachedOrders.save(JSON.parse(raw)); return raw } catch {} return load() }
async function syncWrite() { try { const raw = await cache.get(key); cachedOrders.save(JSON.parse(raw)); return raw } catch {} return load() }
`)
	if want := map[int]string{17: "plain", 18: "plain", 19: "plain", 20: "plain", 21: "plain", 22: "plain", 23: "plain", 24: "plain"}; !maps.Equal(got, want) {
		t.Errorf("states = %v, want %v", got, want)
	}
}

func TestSwallowedParserIdentity(t *testing.T) {
	got := swallowedStates(t, `declare const source: string, key: string;
function direct() { try { return JSON.parse(source) } catch {} return source }
function literal() { try { return (JSON)["parse"](source) } catch {} return source }
function dynamic() { try { return JSON[key](source) } catch {} return source }
function custom(JSON: any) { try { return JSON.parse(source) } catch {} return source }
function decode(atob: any) { try { return atob(source) } catch {} return source }
function customUrl(URL: any) { try { return new URL(source) } catch {} return source }
function sideEffect() { try { save(); return JSON["parse"](source) } catch {} return source }
`)
	if want := map[int]string{4: "plain", 5: "plain", 6: "plain", 7: "plain", 8: "plain"}; !maps.Equal(got, want) {
		t.Errorf("states = %v, want %v", got, want)
	}
}

func TestSwallowedPageFallback(t *testing.T) {
	got := swallowedStates(t, `declare function load(): Promise<string>;
export const getServerSideProps = async () => { try { return {props:{name:await load(),url:"/"}} } catch (err) { console.error(err) } return {props:{url:"/"}} }
async function save() { try { await load() } catch (err) { console.error(err) } return {props:{url:"/"}} }
async function normal() { try { return {props:{name:await load(),url:"/"}} } catch (err) { console.error(err) } return {props:{url:"/"}} }
export async function getStaticProps() { try { return {props:{name:await load()}} } catch (err) { console.error(err) } return {props:{}, ...override} }
function local() { const getStaticProps = async () => { try { return {props:{name:await load(),url:"/"}} } catch (err) { console.error(err) } return {props:{url:"/"}} } }
namespace mismatch { export const getStaticProps = async () => { try { return {props:{name:await load(),url:"/"}} } catch (err) { console.error(err) } return {props:{error:true}} } }
namespace spread { export const getStaticProps = async () => { try { return {props:{name:await load()}} } catch (err) { console.error(err) } return {props:{...override}} } }
namespace write { export const getServerSideProps = async () => { try { await save(); return {props:{saved:true}} } catch (err) { console.error(err) } return {props:{}} } }
namespace enrichment { export const getStaticProps = async () => { try { const name = await load(); return {props:{name}} } catch (err) { console.error(err) } return {props:{}} } }
namespace guarded { export const getServerSideProps = async (host: string) => { try { if (!host) return {props:{}}; log(host); const name = await load(); if (!name) { return {notFound:true} } return {props:{host,name}} } catch (err) { console.error(err) } return {props:{host}} } }
namespace conditionalWrite { export const getStaticProps = async (ready: boolean) => { try { if (ready) { await save(); return {props:{}} } return {props:{ready}} } catch (err) { console.error(err) } return {props:{}} } }
namespace loggedWrite { export const getStaticProps = async () => { try { console.log(await save()); return {props:{saved:true}} } catch (err) { console.error(err) } return {props:{}} } }
`)
	if want := map[int]string{3: "plain", 4: "plain", 5: "plain", 6: "plain", 7: "plain", 8: "plain", 9: "plain", 12: "plain", 13: "plain"}; !maps.Equal(got, want) {
		t.Errorf("states = %v, want %v", got, want)
	}
}

func TestSwallowedLiteralRejectionMethods(t *testing.T) {
	got := swallowedStates(t, `declare function work(): Promise<number>;
function ordinary() { work().catch(() => {}) }
function literal() { work()["catch"](() => {}) }
function handled() { work()["catch"](error => { throw error }) }
function dynamic(method: string) { work()[method](() => {}) }
function local(other: { catch(cb: () => void): void }) { other["catch"](() => {}) }
function rejected() { work()["then"](result => result, () => {}) }
`)
	if want := map[int]string{2: "plain", 3: "plain", 7: "plain"}; !maps.Equal(got, want) {
		t.Errorf("states = %v, want %v", got, want)
	}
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

func TestMissingValueEvidenceRespectsOptionalEvaluation(t *testing.T) {
	got := swallowedStates(t, `declare function read(): any;
function forced() { let config; try { config = read() } catch {} return config!.name }
function asserted() { let config; try { config = read() } catch {} return (config as any).name }
function guarded(enabled: boolean) { let config; try { config = read() } catch {} return enabled && config.name?.trim() }
function key(table: any) { let config; try { config = read() } catch {} return table?.[config.name] }
function argument(send: any) { let config; try { config = read() } catch {} return send?.(config.name) }
function stillFails() { let config; try { config = read() } catch {} return config.name?.trim() }
`)
	want := map[int]string{2: "confirmed", 3: "confirmed", 4: "plain", 5: "plain", 6: "plain", 7: "confirmed"}
	if !maps.Equal(got, want) {
		t.Errorf("states = %v, want %v", got, want)
	}
}

func TestOptionalParseResultDoesNotHideRequiredReads(t *testing.T) {
	got := swallowedStates(t, `declare function read(): string;
function optional() { let levels: string[] | undefined; try { levels = JSON.parse(read()) as string[] } catch {} return levels?.includes("debug") ? ["debug"] : [] }
function required() { let levels; try { levels = JSON.parse(read()) } catch {} return levels.includes("debug") }
function mixed() { let levels; try { levels = JSON.parse(read()) } catch {} return levels?.length || levels.includes("debug") }
function sideEffect() { let levels; try { levels = read() } catch {} return levels?.length }
function shadow(JSON: any) { let levels; try { levels = JSON.parse(read()) } catch {} return levels?.length }
`)
	want := map[int]string{2: "contextual", 3: "confirmed", 4: "plain", 5: "plain", 6: "plain"}
	if !maps.Equal(got, want) {
		t.Errorf("states = %v, want %v", got, want)
	}
}

func TestDetachedFailureLoggingUsesTheRejection(t *testing.T) {
	got := swallowedStates(t, `declare function work(): Promise<void>;
function record() { work().catch(error => { console.error("failed", error) }) }
function background() { void work().catch(error => { console.error(error) }) }
function context() { work().catch(error => { console.error({ error }) }) }
function message() { work().catch(error => console.error("failed", error.message)) }
async function awaited() { await work().catch(error => { console.error(error) }) }
function unrelated() { work().catch(error => { console.error("failed") }) }
function stale() { void work().catch(function* (error) { console.error(error) }) }
work().then(() => console.log("done")).catch(error => { console.error(error) })
`)
	want := map[int]string{2: "contextual", 4: "contextual", 5: "contextual", 6: "plain", 7: "plain", 8: "plain", 9: "plain"}
	if !maps.Equal(got, want) {
		t.Errorf("states = %v, want %v", got, want)
	}
}
