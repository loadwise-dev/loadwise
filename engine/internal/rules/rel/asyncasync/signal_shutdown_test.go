package asyncasync

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/evidence"
)

func TestProcessSignalShutdown(t *testing.T) {
	const source = `
import { NestFactory as Factory } from "@nestjs/core";
import { NestFactory as Other } from "other";
declare const bus: { on(event: string, callback: () => void): void };
async function bootstrap(signal: string) {
  const app = await Factory.create(Module);
  const worker = await Factory.createMicroservice(Module);
  const local = await Other.create(Module);
  let mutable = await Factory.create(Module);
  process.on("SIGTERM", async () => { console.info("stopping"); await app.close(); process.exit(0) });
  process.on("SIGTERM", async () => { console.info("stopping"); process.exit(0); await app.close() });
  process.on("SIGTERM", async () => { process["exit"](1); await app.close() });
  process.once("SIGINT", async () => { await worker.close() });
  process.on("SIGTERM", async () => { try { await app.close() } catch {} });
  process.on("SIGTERM", async () => { await app.close().catch(console.error) });
  process.on("SIGTERM", async () => { await local.close() });
  process.on("SIGTERM", async () => { await mutable.close() });
  process.on("beforeExit", async () => { await app.close() });
  process.on(signal, async () => { await app.close() });
  process.on("SIGTERM", async () => { return; await app.close() });
  bus.on("SIGTERM", async () => { await app.close() });
  function listen(process: typeof bus) {
    process.on("SIGTERM", async () => { await app.close() });
  }
}`
	want := []string{
		`async () => { console.info("stopping"); await app.close(); process.exit(0) }`,
		"async () => { await worker.close() }",
	}
	for _, proofOnly := range []bool{false, true} {
		got := confirmedCalls(t, source, callbackRule, evidence.DroppedCallback, Check, proofOnly)
		if !slices.Equal(got, want) {
			t.Errorf("proofOnly=%t confirmed %q, want %q", proofOnly, got, want)
		}
	}
}

func TestReplacedShutdownMethods(t *testing.T) {
	const source = `
import { NestFactory } from "@nestjs/core";
async function bootstrap() {
  const app = await NestFactory.createApplicationContext(Module);
  process.on("SIGTERM", async () => { await app.close() });
  `
	for _, replacement := range []string{
		`app.close = async () => {}`,
		`const alias = app; alias["close"] = async () => {}`,
		`Object.assign(app, { close: async () => {} })`,
		`process.on = customOn`,
	} {
		for _, proofOnly := range []bool{false, true} {
			got := confirmedCalls(t, source+replacement+"\n}", callbackRule, evidence.DroppedCallback, Check, proofOnly)
			if len(got) != 0 {
				t.Errorf("%s: proofOnly=%t confirmed %q", replacement, proofOnly, got)
			}
		}
	}
}
