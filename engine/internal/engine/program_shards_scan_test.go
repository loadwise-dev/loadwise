package engine_test

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/engine"
	"github.com/loadwise-dev/loadwise/engine/internal/protocol"
	_ "github.com/loadwise-dev/loadwise/engine/internal/registry"
)

// shardedProject has taint that crosses files, findings in several pillars, a file that does not parse, an import of a
// package that is not installed and an input named twice.
var shardedProject = map[string]string{
	"db.ts": `import { Pool } from "pg";
export const pool = new Pool();
export function find(id: string) {
  return pool.query("SELECT * FROM users WHERE id = " + id);
}
`,
	"routes.ts": `import express from "express";
import { find } from "./db";
const app = express();
app.get("/users/:id", async (req, res) => {
  res.send(await find(req.params.id));
});
app.get("/run", (req, res) => {
  eval(String(req.query.code));
  res.end();
});
export default app;
`,
	"loop.ts": `import { pool } from "./db";
export async function load(ids: string[]) {
  const rows = [];
  for (const id of ids) {
    rows.push(await pool.query("SELECT * FROM items WHERE id = $1", [id]));
  }
  return rows;
}
export function forget() {
  load(["a"]);
}
`,
	"view.tsx": `export function View() {
  return <div><img src="x.png" /><div onClick={() => {}}>open</div></div>;
}
`,
	"broken.ts": "export const = ;\n",
	"helpers.ts": `import { missingThing } from "not-installed-anywhere";
export const helper = () => missingThing();
`,
}

// scanShardedLines scans the named files as one program in a number of shards and returns the reply lines.
func scanShardedLines(t *testing.T, root string, names []string, checkers int) []string {
	t.Helper()
	t.Setenv("LOADWISE_PROGRAM_CHECKERS", strconv.Itoa(checkers))
	var inputs []string
	for _, name := range names {
		inputs = append(inputs, filepath.Join(root, name))
	}
	request := &protocol.Request{
		Version:          protocol.Version,
		CurrentDirectory: root,
		Pillars:          []string{"performance", "reliability", "security", "accessibility"},
		OmitInputs:       true,
		Concurrency:      1,
		Jobs: []protocol.Job{{
			Roots:    inputs,
			Inputs:   inputs,
			Settings: map[string]json.RawMessage{"jsx": json.RawMessage(`"react-jsx"`), "allowJs": json.RawMessage("true")},
		}},
	}
	var output bytes.Buffer
	if err := engine.Run(request, &output); err != nil {
		t.Fatal(err)
	}
	return strings.Split(strings.TrimSpace(output.String()), "\n")
}

func scanSharded(t *testing.T, root string, checkers int) []protocol.Reply {
	t.Helper()
	var replies []protocol.Reply
	names := []string{"routes.ts", "db.ts", "loop.ts", "view.tsx", "broken.ts", "helpers.ts", "db.ts"}
	for _, line := range scanShardedLines(t, root, names, checkers) {
		var reply protocol.Reply
		if err := json.Unmarshal([]byte(line), &reply); err != nil {
			t.Fatalf("%v: %s", err, line)
		}
		reply.Timings = nil
		replies = append(replies, reply)
	}
	return replies
}

func TestShardedScanMatchesTheSerialScan(t *testing.T) {
	root := t.TempDir()
	for name, text := range shardedProject {
		if err := os.WriteFile(filepath.Join(root, name), []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	serial := scanSharded(t, root, 1)
	if len(serial) != 3 || serial[1].Outcome == nil {
		t.Fatalf("expected hello, outcome and done replies, got %+v", serial)
	}
	if len(serial[1].Outcome.Groups) == 0 {
		t.Fatal("the serial scan found nothing, so the comparison proves nothing")
	}
	want, _ := json.Marshal(serial)
	for _, checkers := range []int{2, 3, 4, 8} {
		for range 3 {
			sharded := scanSharded(t, root, checkers)
			if got, _ := json.Marshal(sharded); !reflect.DeepEqual(got, want) {
				t.Fatalf("%d checkers:\n%s\nserial:\n%s", checkers, got, want)
			}
		}
	}
}
