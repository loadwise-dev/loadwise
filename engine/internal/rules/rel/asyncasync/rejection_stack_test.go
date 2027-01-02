package asyncasync

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/evidence"
)

func TestRejectionStackRequiresEveryRecursiveAncestor(t *testing.T) {
	// The first visit to leaf depends on both middle and first. Through
	// second, middle is still active but first can now reach the write.
	const source = `
import Redis from "ioredis";
declare const client: Redis;
declare const flag: boolean;
async function first(send?: boolean) { if (send) await client.set("key", "value"); await middle() }
async function second() { await middle() }
async function deeper() { await second() }
async function middle() { await leaf() }
async function leaf() { await middle(); await first(flag); await middle() }
setInterval(async () => { await first(); await first(); await second() }, 1000);
setInterval(async () => { await first(); await first() }, 2000);
setInterval(async () => { await deeper() }, 3000);
setInterval(async () => { await deeper(); await second() }, 4000);`
	want := []string{
		"async () => { await first(); await first(); await second() }",
		"async () => { await deeper(); await second() }",
	}
	for _, proofOnly := range []bool{false, true} {
		got := confirmedCalls(t, source, callbackRule, evidence.DroppedCallback, Check, proofOnly)
		if !slices.Equal(got, want) {
			t.Errorf("proofOnly=%t confirmed %q, want %q", proofOnly, got, want)
		}
	}
}
