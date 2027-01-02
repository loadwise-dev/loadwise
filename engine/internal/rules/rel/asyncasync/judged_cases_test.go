package asyncasync

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/evidence"
)

func TestDecoratedMethodGivesTheCallerNothing(t *testing.T) {
	source := `
import { Mutation } from "vuex-module-decorators";
import { Post } from "@nestjs/common";
function Logged() {
  return function (target: unknown, key: string, descriptor: PropertyDescriptor) {
    const original = descriptor.value;
    descriptor.value = async function (...args: unknown[]) { return original.apply(this, args) };
  };
}
function Silenced(target: unknown, key: string, descriptor: PropertyDescriptor) {
  const original = descriptor.value;
  descriptor.value = function (...args: unknown[]) { original.apply(this, args) };
}
class Store {
  @Mutation async commitUser() { await fetch("/user") }
  @Silenced async silenced() { await fetch("/user") }
  @Post("gather") async route() { await fetch("/user") }
  @Logged() async logged() { await fetch("/user") }
  async run() {
    this.commitUser();
    this.silenced();
    this.route();
    this.logged();
  }
}`
	want := []string{"this.route()", "this.logged()"}
	for _, proofOnly := range []bool{false, true} {
		got := confirmedCalls(t, source, floatingPromiseRule, evidence.DiscardedRejection, FloatingPromisesCheck, proofOnly)
		if !slices.Equal(got, want) {
			t.Errorf("proofOnly=%t confirmed %q, want %q", proofOnly, got, want)
		}
	}
}

func TestSchedulerCallbackContracts(t *testing.T) {
	const source = `
async function consume() {
  const cron = {
    async *schedule(spec: string, task: () => Promise<void>) {
      try { yield await task() } catch (error) { console.error(error) }
    }
  };
  for await (const result of cron.schedule("* * * * *", async () => { await fetch("/consumed") })) {}
}
type TaskFn = (context: unknown) => any | Promise<any>;
declare const nodeCron: { schedule(spec: string, task: TaskFn | string): unknown };
nodeCron.schedule("* * * * *", async () => { await fetch("/task") });
function ignoring(cron: { schedule(spec: string, task: (() => void) | string): void }) {
  cron.schedule("* * * * *", async () => { await fetch("/ignored") });
}
function unknownHost(cron: any) {
  cron.schedule("* * * * *", async () => { await fetch("/unknown") });
}`
	want := []string{`async () => { await fetch("/ignored") }`, `async () => { await fetch("/unknown") }`}
	for _, proofOnly := range []bool{false, true} {
		got := confirmedCalls(t, source, callbackRule, evidence.DroppedCallback, Check, proofOnly)
		if !slices.Equal(got, want) {
			t.Errorf("proofOnly=%t confirmed %q, want %q", proofOnly, got, want)
		}
	}
}

func TestHookThatUsesThePromise(t *testing.T) {
	source := `
declare const hooks: { on(name: string, handler: (value: string) => Promise<boolean>): void };
declare const guards: { on(name: string, handler: (value: string) => unknown): void };
declare const events: { on(name: string, handler: (value: string) => void): void };
declare const untyped: any;
hooks.on("save", async (value) => { await fetch(value); return true });
guards.on("save", async (value) => { await fetch(value) });
untyped.on("save", async (value: string, next: () => void) => { await fetch(value); next() });
untyped.on("check", async (value: string) => { await fetch(value); return false });
events.on("save", async (value) => { await fetch("/typed") });
untyped.on("data", async (value: string) => { await fetch("/untyped") });`
	want := []string{`async (value) => { await fetch("/typed") }`, `async (value: string) => { await fetch("/untyped") }`}
	for _, proofOnly := range []bool{false, true} {
		got := confirmedCalls(t, source, callbackRule, evidence.DroppedCallback, Check, proofOnly)
		if !slices.Equal(got, want) {
			t.Errorf("proofOnly=%t confirmed %q, want %q", proofOnly, got, want)
		}
	}
}
