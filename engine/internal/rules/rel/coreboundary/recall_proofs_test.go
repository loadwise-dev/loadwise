package coreboundary

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/evidence"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
)

// checkProofs runs a rule over source in both modes and expects a confirmation exactly on the lines marked `// proven`.
func checkProofs(t *testing.T, proofRule, reason, source string, check func(*rule.Context, string) []*rule.Finding) {
	t.Helper()
	checkFileProofs(t, "app.ts", proofRule, reason, source, check)
}

func checkFileProofs(t *testing.T, file, proofRule, reason, source string, check func(*rule.Context, string) []*rule.Finding) {
	t.Helper()
	lines := strings.Split(source, "\n")
	for _, proofOnly := range []bool{false, true} {
		project := testprogram.New(t, map[string]string{file: source})
		context := rule.NewContext(project.Engine.Scan, project.Engine, project.File(t, file), "rel")
		context.Scan.ProofOnlyRules = map[string]bool{proofRule: proofOnly}
		proven := map[int]bool{}
		for _, finding := range check(context, file) {
			if finding.String("confidence") == "confirmed" && finding.String("confidenceReason") == reason {
				proven[finding.Line()] = true
			}
		}
		for index, line := range lines {
			if proven[index+1] != strings.HasSuffix(line, "// proven") {
				t.Errorf("proof only %t, line %d %q: proven = %t", proofOnly, index+1, line, proven[index+1])
			}
		}
	}
}

func errorValues(context *rule.Context, file string) []*rule.Finding {
	return CheckErrorValues(context, file, true, true)
}

func TestLoggedAndLeftStackProof(t *testing.T) {
	checkProofs(t, "error-logged-without-stack", evidence.DroppedStack, `declare function write(): Promise<void>;
declare const logger: { error(message: string): void };
declare const retry: { error(message: string): void };
declare const redis: { get(key: string): Promise<string> };
declare const services: { cacheManager: { set(key: string): Promise<void> } };
declare const redisService: { getClient(): { del(key: string): Promise<void> } };
declare const imageCacheFiles: { save(sql: string): Promise<void> };
declare function initCache(sql?: string): Promise<void>;
export async function run() {
  try { await write() } catch (err) { console.error(err.message) } // proven
  try { await write() } catch (err) { logger.error(err.message); return false } // proven
  try { await write() } catch (err) { if (err instanceof Error) { logger.error(err.message) } return {} } // proven
  try { await write() } catch (err) { logger.error(err.message); logger.error("write failed") } // proven
  try { await write() } catch (err) { if (err instanceof Error) logger.error(err.message); else return }
  try { await write() } catch (err) { logger.error(err.message); return { reason: err.message } }
  try { await write() } catch (err) { logger.error(err.message); await write() }
  try { await write() } catch (err) { retry.error(err.message) }
  try { await redis.get("key") } catch (err) { logger.error(err.message) }
  try { await services.cacheManager.set("key") } catch (err) { logger.error(err.message) }
  try { await redisService.getClient().del("key") } catch (err) { logger.error(err.message) }
  try { await imageCacheFiles.save("DELETE FROM ImageCache") } catch (err) { logger.error(err.message) } // proven
  try { await initCache("cache") } catch (err) { logger.error(err.message) } // proven
}`, errorValues)
}

func TestThrownSentenceProof(t *testing.T) {
	checkProofs(t, "throw-non-error", evidence.ThrownSentence, `export function run(kind: number, name: string) {
  if (kind === 1) throw "Dictionary not loaded." // proven
  if (kind === 2) throw `+"`${name} is not installed`"+` // proven
  if (kind === 3) throw "missing " + name // proven
  if (kind === 4) throw "CANCELLED"
  if (kind === 5) throw `+"`${name}`"+`
  if (kind === 6) throw { message: "a b" }
  if (kind === 7) throw false
}`, errorValues)
}

func TestLostCauseProofs(t *testing.T) {
	checkProofs(t, "error-rethrown-without-cause", evidence.DiscardedCause, `declare function save(): Promise<void>;
declare function readFile(path: string): Promise<string>;
export async function run(path: string) {
  try { await save() } catch (first) { try { await save() } catch (err) { throw new Error("undo failed") } } // proven
  try { await readFile(path) } catch (err) { throw new Error("file not found") } // proven
  try { await save() } catch (err) { throw new Error("invalid credentials") }
}`, errorValues)
}

func TestUnheardLaunchProof(t *testing.T) {
	checkProofs(t, "child-process-without-error-listener", evidence.UnheardLaunchFailure, `import { spawn, fork, exec } from "child_process";
export function run(command: string, args: string[]) {
  spawn("yarn", ["install"], { stdio: "inherit" }); // proven
  spawn(command, args); // proven
  fork("./send.js", { detached: true }).unref(); // proven
  spawn(command, args, { stdio: "inherit" });
  spawn(command, args, { stdio: ["ignore", "inherit", "inherit"] });
  spawn(command, args, { stdio: [0, 1, 2] });
  spawn("yarn build", { shell: true });
  spawn("taskkill", ["/T"]);
  exec("pg_dump db");
  spawn("bun", ["run", ...args], { stdio: "inherit" });
  spawn("sh", ["-c", "rm -rf tmp"]);
  spawn(process.execPath, ["server.js"]);
  spawn("sh", ["./watch.sh"]); // proven
}`, CheckChildProcesses)
}

func TestUnheardScriptLaunchInAnotherDirectory(t *testing.T) {
	checkFileProofs(t, "scripts/build.ts", "child-process-without-error-listener", evidence.UnheardLaunchFailure, `import { spawn, exec } from "child_process";
import * as path from "node:path";
import { resolve as resolvePath } from "path";
import custom from "./custom";
export function run(command: string, args: string[], root: string) {
  const child = spawn("yarn", ["install"], { cwd: root, stdio: "inherit" }); // proven
  child.on("close", () => {});
  spawn("node", args, { cwd: root, detached: true }).unref(); // proven
  spawn("node", args, { cwd: "../build" }); // proven
  spawn("node", args, { cwd: path.join(process.cwd(), "out") }); // proven
  const checkout = resolvePath(__dirname, root);
  spawn("node", args, { cwd: checkout }); // proven
  spawn("node", args, { cwd: args.join("out") });
  spawn("node", args, { cwd: custom.resolve("out") });
  const join = (folder: string) => ".";
  spawn("node", args, { cwd: join("out") });
  spawn("node", args, { cwd: root }).on("error", () => {});
  spawn("node", args, { cwd: root, shell: true });
  spawn("node", args, { cwd: undefined });
  spawn("node", args, { cwd: void 0 });
  spawn("node", args, { cwd: null });
  spawn("node", args, { cwd: "." });
  spawn("node", args, { cwd: "./out/.." });
  spawn("node", args, { cwd: process.cwd() });
  spawn("node", args, { cwd: __dirname });
  spawn("node", args, { cwd: path.resolve(".") });
  spawn("node", args, { cwd: path.join(__dirname, "..") });
  const here = process.cwd();
  spawn("node", args, { cwd: here });
  const options = { cwd: root };
  options.cwd = here;
  spawn("node", args, options);
  spawn("node", args);
  spawn(command, args, { cwd: root });
  exec("node", { cwd: root });
}`, CheckChildProcesses)
}

func TestDetachedScriptLaunchRequiresUnrefAndNoListener(t *testing.T) {
	checkFileProofs(t, "scripts/launch.ts", "child-process-without-error-listener", evidence.UnheardLaunchFailure, `import { spawn } from "node:child_process";
export function run(command: string, args: string[], background: boolean, options: object) {
  try {
    spawn("node", ["tracker.js"], { detached: true, stdio: "ignore" }).unref(); // proven
  } catch {}
  const watcher = spawn("sh", ["watch.sh", ...args], { detached: true, stdio: ["ignore", 4, 4] }); // proven
  watcher.unref();
  watcher.once("exit", () => {});
  const handled = spawn("node", ["job.js"], { detached: true });
  handled.on("error", () => {});
  handled.unref();
  const foreground = spawn("node", args, { detached: true });
  void foreground.unref;
  spawn("node", args, { detached: true }).on("error", () => {}).unref();
  spawn("node", args, { detached: false }).unref();
  spawn("node", args, { detached: background }).unref();
  spawn("node", args, { detached: true, ...options }).unref();
  spawn("node", args, { detached: true, shell: true }).unref();
  spawn("taskkill", args, { detached: true }).unref();
  spawn("node", args, { detached: true, stdio: "inherit" }).unref();
  spawn("node", args, { detached: true, stdio: ["inherit", "inherit", "inherit"] }).unref();
  spawn("node", args, { detached: true, stdio: [0, 1, 2] }).unref();
  spawn("node", args, { detached: true, stdio: ["ignore", "inherit", 2, "ipc"] }).unref();
  spawn("node", args, { detached: true, stdio: ["ignore", "pipe", "pipe"] }).unref(); // proven
  spawn(command, args, { detached: true, stdio: "ignore" }).unref();
  const escaped = spawn("node", args, { detached: true });
  escaped.unref();
  return escaped;
}`, CheckChildProcesses)
}

func TestUnheardLaunchReadsItsOptions(t *testing.T) {
	checkProofs(t, "child-process-without-error-listener", evidence.UnheardLaunchFailure, `import { spawn, fork } from "child_process";
const shellOptions = { shell: true };
const plainOptions = { cwd: "/srv" };
const argumentList = ["run", "build"];
export function run(given: { shell?: boolean }, shell: boolean, rest: [string[]]) {
  spawn("npm", ["run", "build"], shellOptions);
  spawn("npm run build", shellOptions);
  spawn("npm", ["run", "build"], { ...shellOptions });
  spawn("npm", ["run", "build"], { shell });
  spawn("npm", ["run", "build"], given);
  spawn("npm", ["run", "build"], { cwd: "/srv", ...given });
  spawn("npm run build", given);
  spawn("npm", ...rest);
  const changed: { shell?: boolean } = {};
  changed.shell = true;
  spawn("npm", ["run", "build"], changed);
  spawn("npm", ["run", "build"], plainOptions); // proven
  spawn("npm", ["run", "build"], { ...plainOptions }); // proven
  spawn("npm", ["run", "build"], { ...given, shell: false }); // proven
  spawn("npm", argumentList); // proven
  fork("./send.js", [], given); // proven
}`, CheckChildProcesses)
}

func TestUncheckedRemoteAnswerWithCallTrivia(t *testing.T) {
	// Separate files keep ordinary calls from satisfying the other case's file filter.
	checkProofs(t, "unguarded-boundary-access", evidence.UncheckedAnswer, `export async function read() {
  const response = await fetch /* remote */ ("https://api.example.com/me");
  const body = await response.json();
  body.user.name; // proven
}`, CheckBoundaryAccess)
	checkProofs(t, "unguarded-boundary-access", evidence.UncheckedAnswer, `export async function read() {
  const response = await fetch("https://api.example.com/me");
  const body = await response
    .json( /* empty */ );
  body.user.name; // proven
  const local = await (await fetch("/api/me")).json( );
  local.user.name;
}`, CheckBoundaryAccess)
}

func TestUncheckedRemoteAnswerProof(t *testing.T) {
	checkProofs(t, "unguarded-boundary-access", evidence.UncheckedAnswer, `const API = process.env.API || "https://api.example.com";
export async function run(base: string) {
  const first = await (await fetch(API + "")).json();
  const one = await (await fetch(`+"`${API}/links`"+`)).json();
  one.pagination.total; // proven
  const response = await fetch("https://api.example.com/me");
  const two = await response.json();
  two.accounts[0].id; // proven
  const own = await (await fetch("/api/me")).json();
  own.user.name;
  const local = await (await fetch("http://localhost:3000/me")).json();
  local.user.name;
  const configured = await (await fetch(base)).json();
  configured.user.name;
  const checked = await (await fetch("https://api.example.com/me")).json();
  if (checked.message === "FORBIDDEN") return;
  checked.groups.length;
  const saved = await (await fetch("https://api.example.com/me")).json();
  assertSuccess(saved);
  saved.response.length;
}`, CheckBoundaryAccess)
}

func TestRemoteAnswerHost(t *testing.T) {
	for _, host := range []string{
		"localhost", "api.localhost", "a.b.LOCALHOST.:8080", "example.com@localhost",
		"127.1", "127.9.8.7:3000", "0177.0.0.1", "0x7f.0.0.1", "2130706433",
		"0.0.0.0", "[::1]:8080", "[::ffff:127.0.0.1]",
	} {
		if isRemoteText("http://" + host + "/events") {
			t.Errorf("treated %s as an external host", host)
		}
	}
	for _, host := range []string{"localhost.example.org", "api.notlocalhost", "192.0.2.1:8080"} {
		if !isRemoteText("https://" + host + "/events") {
			t.Errorf("missed external host %s", host)
		}
	}
}

func TestUncheckedRemoteAnswerFromLocalBuilder(t *testing.T) {
	checkProofs(t, "unguarded-boundary-access", evidence.UncheckedAnswer, `export async function run(region: string) {
  function calendar(region: string) { return `+"`https://calendar.example.com/${region}/events`"+`; }
  const response = await fetch(calendar(region));
  const body = await response.json();
  body.calendars.find(item => item.primary); // proven
  const checked = await (await fetch(calendar(region))).json();
  validate(checked);
  checked.events.length;
  function dynamic(host: string) { return `+"`https://${host}/events`"+`; }
  const unknown = await (await fetch(dynamic(region))).json();
  unknown.events.length;
  function regional(domain: string) { return `+"`https://calendar.example.${domain}/events`"+`; }
  const unverified = await (await fetch(regional(region || "com"))).json();
  unverified.events.length;
  function tenant(name: string) { return `+"`https://api.dev.${name}.localhost/events`"+`; }
  const loopback = await (await fetch(tenant(region))).json();
  loopback.events.length;
  function local() { return "http://api.localhost:8080/events"; }
  const own = await (await fetch(local())).json();
  own.events.length;
  function mixed() { if (region) return "/events"; return "https://api.example.com/events"; }
  const maybe = await (await fetch(mixed())).json();
  maybe.events.length;
  function changed() { return "https://api.example.com/events"; }
  changed = () => "/events";
  const replaced = await (await fetch(changed())).json();
  replaced.events.length;
  function indirect() { return calendar(region); }
  const nested = await (await fetch(indirect())).json();
  nested.events.length;
}
export async function shadowed(fetch: any) {
  function endpoint() { return "https://api.example.com/events"; }
  const result = await (await fetch(endpoint())).json();
  result.events.length;
}`, CheckBoundaryAccess)
}

func TestUncheckedRemoteAnswerTemplateAuthority(t *testing.T) {
	checkProofs(t, "unguarded-boundary-access", evidence.UncheckedAnswer, `export async function run(region: string) {
  const base = "https://api.example.com";
  const direct = await (await fetch(`+"`https://api.dev.${region}.localhost/events`"+`)).json();
  direct.events.length;
  const extended = await (await fetch(`+"`${base}.localhost/events`"+`)).json();
  extended.events.length;
  const adjacent = await (await fetch(`+"`${base}${region}/events`"+`)).json();
  adjacent.events.length;
  const eventsBase = "https://api.example.com/events/";
  const events = await (await fetch(`+"`${eventsBase}${region}`"+`)).json();
  events.data.length; // proven
  const queryBase = "https://api.example.com?region=";
  const filtered = await (await fetch(`+"`${queryBase}${region}`"+`)).json();
  filtered.data.length; // proven
  const fragmentBase = "https://api.example.com#";
  const tagged = await (await fetch(`+"`${fragmentBase}${region}`"+`)).json();
  tagged.data.length; // proven
  const localBase = "http://api.localhost/events/";
  const local = await (await fetch(`+"`${localBase}${region}`"+`)).json();
  local.data.length;
  const query = await (await fetch(`+"`https://api.example.com?region=${region}`"+`)).json();
  query.events.length; // proven
  const path = await (await fetch(`+"`${base}/${region}`"+`)).json();
  path.events.length; // proven
}`, CheckBoundaryAccess)
}

func TestUnheardLaunchInDeveloperScripts(t *testing.T) {
	const source = `import { spawn } from "child_process";
export function run(command: string) {
  spawn(command);
}`
	for file, shown := range map[string]bool{
		"src/launch.ts": true, "packages/cli/src/Build.ts": true, "src/tools/shell.ts": true, "packages/agent/src/tools/run.ts": true,
		"scripts/dev-up.ts": false, "tools/gx/dev-up.ts": false, "tools/tj/src/sh.ts": false, "packages/core/bench/run.ts": false,
	} {
		project := testprogram.New(t, map[string]string{file: source})
		context := rule.NewContext(project.Engine.Scan, project.Engine, project.File(t, file), "rel")
		findings := CheckChildProcesses(context, file)
		if len(findings) != 1 {
			t.Fatalf("%s: findings = %d, want 1", file, len(findings))
		}
		if confirmed := findings[0].String("confidence") == "confirmed"; confirmed != shown {
			t.Errorf("%s: confirmed = %t, want %t", file, confirmed, shown)
		}
	}
}
