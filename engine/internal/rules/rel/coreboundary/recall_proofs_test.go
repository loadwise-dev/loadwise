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
	const file = "app.ts"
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
  spawn("yarn build", { shell: true });
  spawn("taskkill", ["/T"]);
  exec("pg_dump db");
  spawn("bun", ["run", ...args], { stdio: "inherit" });
  spawn("sh", ["-c", "rm -rf tmp"]);
  spawn(process.execPath, ["server.js"]);
  spawn("sh", ["./watch.sh"]); // proven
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
