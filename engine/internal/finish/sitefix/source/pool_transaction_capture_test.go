package source

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
)

func TestPoolTransactionParameterDefaults(t *testing.T) {
	const cleanup = "try { await work(); } catch (error) { await close(); throw error; }"
	const closePool = "close = () => pool.end()"
	for _, sample := range []struct {
		name, parameters, during, after string
		wantFix                         bool
	}{
		{"failure cleanup", closePool, cleanup, "", false},
		{"after release", closePool, "await work();", "await close();", true},
		{"parameter alias", "db = pool, close = () => db.end()", cleanup, "", false},
		{"destructured parameter", "{ close = () => pool.end() } = {}", cleanup, "", false},
		{"unrelated cleanup", "close = () => file.close()", cleanup, "", true},
	} {
		t.Run(sample.name, func(t *testing.T) {
			code := "async function transfer(pool, " + sample.parameters + ") {\n" +
				"  await pool.query('BEGIN');\n  " + sample.during +
				"\n  await pool.query('COMMIT');\n  " + sample.after + "\n}"
			checkPoolCaptureFix(t, code, sample.wantFix)
		})
	}
}

func TestPoolTransactionLocalCaptures(t *testing.T) {
	const closePool = "const close = () => pool.end();"
	const read = "async function read() { return pool.query('SELECT 1'); }"
	const begin = "await pool.query('BEGIN');"
	const commit = "await pool.query('COMMIT');"
	for _, sample := range []struct {
		name, before, during, after string
		wantFix                     bool
	}{
		{"close", closePool, "await close();", "", false},
		{"nested finally", closePool, "try { await work(); } finally { await close(); }", "", false},
		{"named helper", read, "await read();", "", false},
		{"hoisted helper", "", "await read();", read, false},
		{"pool alias", "const db = pool;", "await db.query('SELECT 1');", "", false},
		{"alias chain", "const db = pool; const fetch = () => db.query('SELECT 1');", "await fetch();", "", false},
		{"bound query", "const query = pool.query.bind(pool);", "await query('SELECT 1');", "", false},
		{"assigned alias", "let db; db = pool;", "await db.query('SELECT 1');", "", false},
		{"destructured alias", "const { query: run } = pool;", "await run('SELECT 1');", "", false},
		{"pool default", "const { db = pool } = file;", "await db.query('SELECT 1');", "", false},
		{"other default", "const { db = other, unused = pool } = file;", "await db.query('SELECT 1');", "", true},
		{"nested default", "const { sources: [, db = pool] } = file;", "await db.query('SELECT 1');", "", false},
		{"passed callback", read, "await run(read);", "", false},
		{"unrelated callback", read, "await run(other);", "", true},
		{"unrelated receiver", closePool, "await file.close();", "await close();", true},
		{"shadowed parameter", "const close = (pool) => pool.end();", "await close(other);", "", true},
		{"settled result", "const info = await pool.query('SELECT 1');", "await use(info.rows);", "", true},
		{"separate bindings", "const close = () => pool.end(), flush = () => file.close();", "await flush();", "", true},
		{"mutual recursion", closePool + " function left() { right() } function right() { left() }", "if (active) left();", "", true},
	} {
		t.Run(sample.name, func(t *testing.T) {
			code := "async function transfer(pool, other, file) {\n  " + sample.before + "\n  " +
				begin + "\n  " + sample.during + "\n  " + commit + "\n  " + sample.after + "\n}"
			checkPoolCaptureFix(t, code, sample.wantFix)
		})
	}
}

func checkPoolCaptureFix(t *testing.T, code string, wantFix bool) {
	t.Helper()
	file := sitefix.NewFile("transfer.ts", "/project/transfer.ts", code, nil)
	offset := strings.Index(code, "query('BEGIN')")
	result := transactionOnPool(sitefix.Input{File: file, Node: sitefix.NodeAt(file, offset), Offset: offset})
	if (result != nil) != wantFix {
		t.Fatalf("fix available = %v, want %v", result != nil, wantFix)
	}
}
