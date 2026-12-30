package queryloopsquery

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/collections"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
)

func TestLoopQueriesDistinguishGrowthFromInPlaceUpdates(t *testing.T) {
	const source = `
async function load(more: number[]) {
  const queue = [1];
  queue["push"](...more);
  for (const id of queue) await pushed(id);
  const seed = [1];
  (seed as number[])?.unshift(...more);
  for (const id of seed) await prepended(id);
  const fixed = [1, 2];
  fixed.fill(3);
  for (const id of fixed) await filled(id);
  const pair = [1, 2];
  pair.copyWithin(0, 1);
  for (const id of pair) await copied(id);
  const small = [1];
  function shadow(small: number[]) { small["push"](...more); }
  for (const id of small) await unchanged(id);
}
`
	project := testprogram.New(t, map[string]string{"growth.ts": source})
	file := project.File(t, "growth.ts")
	for _, sample := range []struct {
		call   string
		report bool
	}{
		{"pushed(", true}, {"prepended(", true}, {"filled(", false}, {"copied(", false}, {"unchanged(", false},
	} {
		call := findCall(t, file, sample.call)
		if got := ShouldReportLoopQuery(call, project.Checker, model.LoopQueryOptions{}); got != sample.report {
			t.Errorf("%s report = %v, want %v", sample.call, got, sample.report)
		}
	}
}

func TestLoopQueriesDistinguishEventStreamsFromBatches(t *testing.T) {
	const source = `
import {setInterval} from "node:timers/promises";
import {on as listen} from "node:events";
import * as events from "events";
import {setInterval as ticks} from "timers/promises";
import {on} from "other";
async function collect() {
  for await (const _ of setInterval(1000)) await heartbeat();
  for await (const [id] of listen(bus, "order")) await update(id);
  for await (const [id] of events.on(bus, "change")) await apply(id);
  for await (const _ of ticks(1000)) await refresh();
  for await (const row of db.cursor()) await load(row);
  for await (const row of on(batch)) await other(row);
  for await (const [ids] of events.on(bus, "batch")) {
    for (const id of ids) await nested(id);
  }
}
async function shadow(setInterval) {
  for await (const value of setInterval()) await save(value);
}
`
	project := testprogram.New(t, map[string]string{"queries.ts": source})
	file := project.File(t, "queries.ts")
	for _, sample := range []struct {
		call   string
		report bool
	}{
		{"heartbeat(", false}, {"update(", false}, {"apply(", false}, {"refresh(", false},
		{"load(", true}, {"other(", true}, {"nested(", true}, {"save(", true},
	} {
		call := findCall(t, file, sample.call)
		owner := collections.FindRepeatOwner(call, project.Checker)
		if owner == nil {
			t.Fatalf("lost repeating scope for %s", sample.call)
		}
		if got := ShouldReportLoopQuery(call, project.Checker, model.LoopQueryOptions{Owner: owner}); got != sample.report {
			t.Errorf("%s report = %v, want %v", sample.call, got, sample.report)
		}
	}
}
