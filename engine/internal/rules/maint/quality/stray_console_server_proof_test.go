package quality

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func TestStrayConsoleNeedsProofOfAServer(t *testing.T) {
	const tooling = `{"dependencies":{"chalk":"5"},"devDependencies":{"express":"4"}}`
	const service = `{"dependencies":{"express":"4"}}`
	const helper = "export function load() { console.log(data); }"
	for _, sample := range []struct {
		name, file, manifest, code string
		contextual                 bool
	}{
		{"task", "tasks/sync.js", tooling, "async function main() { console.log(data); } main();", true},
		{"folder that only sets its module type", "jobs/sync.js", tooling, "async function main() { console.log(data); } main();", true},
		{"helper of a tool", "src/load.ts", tooling, helper, true},
		{"task of a service", "tasks/sync.js", service, "async function main() { console.log(data); } main();", true},
		{"module of a service", "src/load.ts", service, helper, false},
		{"service folder", "backend/load.ts", tooling, helper, false},
		{"service package", "src/load.ts", tooling, "import { Pool } from 'pg'; " + helper, false},
		{"required service package", "src/load.js", tooling, "const app = require('fastify')(); console.log(data);", false},
		{"request handler", "src/load.ts", tooling, "export const load = (req, res) => { console.log(data); };", false},
		{"route", "src/load.ts", tooling, "app.get('/orders', () => { console.log(data); });", false},
		{"map lookup", "src/load.ts", tooling, "cache.get('orders'); console.log(data);", true},
		{"existing logger", "src/load.ts", tooling, "logger.info('start'); console.log(data);", false},
		{"desktop application", "src/load.ts", `{"devDependencies":{"electron":"30"}}`, helper, false},
		{"module with a Prisma client", "src/orders.ts", tooling, "import { PrismaClient } from '@prisma/client'; export async function createOrder(order) { console.log(order); }", false},
		{"module with Drizzle", "src/orders.ts", tooling, "import { eq } from 'drizzle-orm/pg-core'; " + helper, false},
		{"module of a package that needs Prisma", "src/load.ts", `{"dependencies":{"@prisma/client":"6"}}`, helper, false},
		{"seed script with a Prisma client", "prisma/seed.ts", tooling, "import { PrismaClient } from '@prisma/client'; const db = new PrismaClient(); async function main() { await db.user.create({}); console.log(data); } main();", true},
		{"Firebase trigger", "src/index.js", tooling, "const functions = require('firebase-functions'); exports.createOrder = functions.https.onCall((order) => { console.log(order); });", false},
		{"cloud function", "src/index.ts", tooling, "import { http } from '@google-cloud/functions-framework'; http('load', () => { console.log(data); });", false},
		{"Azure function", "src/index.ts", tooling, "import { app } from '@azure/functions'; app.timer('load', { handler: () => { console.log(data); } });", false},
		{"gRPC service", "src/index.ts", tooling, "import * as grpc from '@grpc/grpc-js'; " + helper, false},
		{"chat bot", "src/index.ts", tooling, "import { Client } from 'discord.js'; new Client().on('ready', () => { console.log(data); });", false},
		{"Telegram bot", "src/index.ts", tooling, "import { message } from 'telegraf/filters'; " + helper, false},
		{"Slack bot", "src/index.ts", tooling, "import { App } from '@slack/bolt'; " + helper, false},
		{"message broker", "src/index.ts", tooling, "import mqtt from 'mqtt'; mqtt.connect(url).on('message', () => { console.log(data); });", false},
		{"job queue", "src/index.ts", tooling, "import PgBoss from 'pg-boss'; " + helper, false},
		{"Express entry", "index.js", service, "const app = require('./app'); console.log(data); app.listen(3000);", false},
		{"port from the environment", "index.js", tooling, "const server = require('./app'); console.log(data); server.listen(process.env.PORT || 3000);", false},
		{"port option", "index.js", tooling, "const server = require('./app'); console.log(data); server.listen({ port: 80 });", false},
		{"event subscription", "index.js", tooling, "const history = require('./app'); console.log(data); history.listen((port) => { update(port); });", true},
		{"named event subscription", "index.js", tooling, "const bus = require('./app'); console.log(data); bus.listen('change', update);", true},
		{"Bun server", "index.ts", tooling, "console.log(data); Bun.serve({ fetch });", false},
		{"Deno server", "index.ts", tooling, "console.log(data); Deno.serve(fetch);", false},
		{"other serve method", "index.ts", tooling, "console.log(data); tennis.serve(ball);", true},
		{"entry that starts an imported server", "index.ts", tooling, "import { startServer as boot } from './app'; console.log(data); await boot();", false},
		{"test configuration with an echo server", "karma.conf.js", tooling, "const { createEchoServer } = require('./support/echo-server'); createEchoServer(9966).then(() => console.log(data));", true},
		{"no dependencies listed", "src/load.ts", "{}", helper, false},
	} {
		path := "/repo/" + sample.file
		text := "import 'node:path';\n" + sample.code
		files := vfstest.FromMap(map[string]string{"/repo/package.json": sample.manifest, "/repo/jobs/package.json": `{"type":"module"}`, path: text}, true)
		got := CheckStrayConsole(files, parseTypeScript(text, path), sample.file, ConsolePolicy{Options: &core.CompilerOptions{}})
		if len(got) != 1 {
			t.Errorf("%s: got %d findings, want 1", sample.name, len(got))
			continue
		}
		if reason := got[0].String("contextualReason"); (reason != "") != sample.contextual {
			t.Errorf("%s: reason = %q, want contextual = %v", sample.name, reason, sample.contextual)
		}
	}
}
