package asyncasync

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/evidence"
)

func TestDroppedEntryHandler(t *testing.T) {
	const source = `
type Handler = (event: string) => void | Promise<void>;
type Handlers = Record<string, Handler>;
declare const emitter: { on(name: string, callback: (event: string) => void): void };
declare const hooks: { on(name: string, callback: (event: string) => Promise<void>): void };
function attach(handlers: Handlers) {
  for (const [name, handle] of Object.entries(handlers) as Array<[string, Handler]>) {
    emitter.on(name, async event => { await handle(event) });
    emitter.on(name, async event => await handle(event));
    emitter.on(name, async event => { if (false) await handle(event) });
    emitter.on(name, async event => { return; await handle(event) });
    emitter.on(name, async event => { const later = async () => await handle(event) });
    emitter.on(name, async event => { try { await handle(event) } catch { return } });
    hooks.on(name, async event => { await handle(event) });
  }
}
function attachSync(handlers: Record<string, () => void>) {
  for (const [name, sync] of Object.entries(handlers)) {
    emitter.on(name, async () => { await sync() });
  }
}
function local() {
  const handlers: Handlers = { unused: async () => {} };
  for (const [name, own] of Object.entries(handlers)) {
    emitter.on(name, async event => { await own(event) });
  }
}
function changed(handlers: Handlers) {
  handlers = {};
  for (const [name, replacement] of Object.entries(handlers)) {
    emitter.on(name, async event => { await replacement(event) });
  }
}
function custom(handlers: Handlers, Object: { entries(h: Handlers): [string, Handler][] }) {
  for (const [name, wrapped] of Object.entries(handlers)) {
    emitter.on(name, async event => { await wrapped(event) });
  }
}`
	want := []string{`async event => { await handle(event) }`, `async event => await handle(event)`}
	for _, proofOnly := range []bool{false, true} {
		got := confirmedCalls(t, source, callbackRule, evidence.DroppedCallback, Check, proofOnly)
		if !slices.Equal(got, want) {
			t.Errorf("proofOnly=%t confirmed %q, want %q", proofOnly, got, want)
		}
	}
}
