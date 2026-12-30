package coreresource

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
)

func TestWrappedPoolCheckoutCallbacks(t *testing.T) {
	const filename = "pool.ts"
	project := testprogram.New(t, map[string]string{
		"node_modules/mysql2/index.d.ts": `
export interface Connection { query(sql: string): void; release(): void; destroy(): void }
export type Callback = (error: unknown, connection: Connection) => void;
export const pool: { getConnection(callback: Callback): void };
`,
		filename: `import {pool, Callback} from "mysql2";
declare const method: string, forward: (value: unknown) => void;
pool.getConnection((error, conn) => conn.query("select 1"));
pool.getConnection(((error, conn) => conn.query("select 1")));
pool.getConnection((function(error, conn) { conn.query("select 1") }) as Callback);
pool.getConnection(((error, conn) => conn.query("select 1")) satisfies Callback);
pool?.["getConnection"]?.((error, conn) => conn.query("select 1"));
pool.getConnection(((error, conn) => conn.release()));
pool["getConnection"](((error, conn) => conn["destroy"]()) as Callback);
pool.getConnection(((error, conn) => forward(conn)) satisfies Callback);
pool[method]((error, conn) => conn.query("select 1"));
const fake = { getConnection(callback: Callback) {} };
fake.getConnection(((error, conn) => conn.query("select 1")));
`,
	})
	context := rule.NewContext(project.Engine.Scan, project.Engine, project.File(t, filename), "rel")
	CheckCallbackCheckouts(context)
	var lines []int
	for _, finding := range context.Findings() {
		lines = append(lines, finding.Line())
	}
	if want := []int{3, 4, 5, 6, 7}; !slices.Equal(lines, want) {
		t.Errorf("reported lines = %v, want %v", lines, want)
	}
}
