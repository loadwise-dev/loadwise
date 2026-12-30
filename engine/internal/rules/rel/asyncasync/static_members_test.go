package asyncasync

import "testing"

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
