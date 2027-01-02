package asyncasync

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func TestAsyncStaticMemberCallbacks(t *testing.T) {
	checkAsyncReports(t, Check, `
import express from "express";
import {parentPort} from "node:worker_threads";
import {Probot} from "probot";
declare function load(): Promise<void>;
declare const emitter: any;
const router = express.Router();
function route() { router.get("/", (async (req, res) => { await load() })) }
function bracketRoute() { router["get"]("/", async (req, res) => { await load() }) }
function middleware() { router["get"]("/", (async (req, res, next) => { await load() })) }
function bracketListener() { emitter["on"]("ready", (async () => { await load() })) }
function dynamic(key: string) { emitter[key]("ready", async () => { await load() }) }
function visitor() { emitter["on"](() => true, async () => { await load() }) }
function worker() { parentPort["on"]("message", async () => { await load() }) }
function webhook(bot: Probot) { bot["on"]("issues.opened", async () => { await load() }) }
function handled() { emitter.on("ready", async () => { await load()["catch"](() => {}) }) }
function timer() { globalThis["setTimeout"](async () => { await load() }, 1) }
`, []string{"route", "bracketRoute", "bracketListener", "timer"})
}

func TestRouteRegistrationCatchesItsOwnHandler(t *testing.T) {
	const source = `
import express from "express";
import { local } from "./local";
function report(error) {}
async function load() { throw Error() }
const router = express.Router();
function real() { router.get("/", async (req, res) => { await load() }) }
function delegated() { router.get("/", async (req, res, next) => { await load() }) }
function guarded() { router.get("/", async (req, res) => { try { await load() } catch {} }) }
function handled() { local["get"]("/", async (req, res) => { await load() }) }
function shadowed() {
  const router = { get(path, handler) { handler({}, {}).catch(report) } };
  router.get("/", async (req, res) => { await load() });
}
function forwarded() {
  const proxy = { get(path, handler) { router.get(path, handler) } };
  proxy.get("/", async (req, res) => { await load() });
}
function unrelated() {
  const proxy = { get(path, handler, other) { other({}, {}).catch(report); router.get(path, handler) } };
  proxy.get("/", async (req, res) => { await load() }, load);
}
function nested() {
  const proxy = { get(path, handler) { router.get(path, handler); return (handler) => handler({}, {}).catch(report) } };
  proxy.get("/", async (req, res) => { await load() });
}
function rethrows() {
  const proxy = { get(path, handler) { handler({}, {}).catch(error => { throw error }) } };
  proxy.get("/", async (req, res) => { await load() });
}
function overwritten() {
  const proxy = { get(path, handler) { handler({}, {}).catch(report) } };
  proxy.get = router.get.bind(router);
  proxy.get("/", async (req, res) => { await load() });
}`
	project := testprogram.New(t, map[string]string{
		"package.json":    `{"dependencies":{"express":"^4.18.2"}}`,
		"v5/package.json": `{"dependencies":{"express":"^5.0.0"}}`,
		"v5/routes.ts":    source,
		"v4/routes.ts":    source,
		"v4/legacy.js":    source,
		"v4/only.js": `
function localRoute() {
  const local = { get: (path, handler) => handler({}, {}).catch(() => {}) };
  local.get("/", async (req, res) => { await load() });
}
function external(router) { router.get("/", async (req, res) => { await load() }) }`,
		"v4/local.ts": `export const local = { get(path, handler) { return handler({}, {}).catch(() => {}) } };`,
	})
	for _, name := range []string{"v4/routes.ts", "v4/legacy.js", "v4/only.js", "v5/routes.ts"} {
		file := project.File(t, name)
		context := rule.NewContext(project.Engine.Scan, project.Engine, file, "rel")
		var got []string
		context.Reporter = func(_ *rule.Context, report rule.Report) {
			got = append(got, tsx.FindAncestor(report.Node, ast.IsFunctionDeclaration).Name().Text())
		}
		for _, node := range tsx.Preorder(file) {
			if ast.IsCallExpression(node) {
				Check(node, context)
			}
		}
		want := []string{"real", "forwarded", "unrelated", "nested", "rethrows", "overwritten"}
		switch name {
		case "v4/only.js":
			want = []string{"external"}
		case "v5/routes.ts":
			want = nil
		}
		if !slices.Equal(got, want) {
			t.Errorf("%s reports = %q, want %q", name, got, want)
		}
	}
}

func TestFloatingPromiseStaticMemberHandlers(t *testing.T) {
	checkAsyncReports(t, FloatingPromisesCheck, `
declare function load(): Promise<string>;
async function handled() { load()["catch"](() => "fallback") }
async function nested() { load()["catch"](() => "fallback")["finally"]() }
async function then() { load()["then"](undefined, () => "fallback") }
async function missing() { load()["catch"]() }
async function rethrow() { load()["catch"](error => { throw error }) }
async function failedThen() { load()["then"](() => { throw Error() }, () => "fallback") }
`, []string{"missing", "rethrow", "failedThen"})
}
