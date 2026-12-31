package filesindex_test

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/analyzers/sec"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	_ "github.com/loadwise-dev/loadwise/engine/internal/rules/sec/filesindex"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const pgTypes = `export interface QueryConfig { text: string; values?: any[] }
export declare class ClientBase { query(text: string | QueryConfig, values?: any[]): Promise<{ rows: any[] }>; escapeIdentifier(text: string): string; escapeLiteral(text: string): string; }
export declare class Client extends ClientBase {}
export declare class Pool { query(text: string | QueryConfig, values?: any[]): Promise<{ rows: any[] }>; }
export declare function escapeIdentifier(text: string): string;`

const pgHandlerStart = `import express from 'express';
import { Client, Pool } from 'pg';
import knex from 'knex';
const store = knex({ client: 'pg' });
const pool = new Pool(); declare const client: Client; declare function stored(): string; declare function change(parts: string[]): void;
const app = express();
app.get('/go', async (req, res) => { const name = req.query.name as string; `

func TestPgDynamicQueryText(t *testing.T) {
	const shown, contextual, quiet = "shown", "contextual", ""
	// The registered entry, so that the context a scan really hands the check is tested too.
	if err := rule.Verify(); err != nil {
		t.Fatal(err)
	}
	entries := rule.Entries(sec.HookCall)
	registered := entries[slices.IndexFunc(entries, func(entry *rule.Entry) bool { return entry.Name == "pg-dynamic-query#check" })]
	for _, test := range []struct{ body, want string }{
		{"await pool.query(`select id from t where n = '${name}'`);", shown},
		{"await pool.query('select id from t where n = ' + name);", shown},
		{"let sql = 'select id from t'; if (name) { sql += ` where n = '${name}'`; } await pool.query(sql);", shown},
		{"let sql = 'select id from t'; sql = sql + ` where n = '${name}'`; await pool.query({ text: sql });", shown},
		{"await pool.query([\"select id from t where n = '\", name, \"'\"].join(''));", shown},
		{"const where = ['true']; where.push(`n = '${name}'`); await pool.query(`select id from t where ${where.join(' and ')}`);", shown},
		{"const where = ['true']; change(where); await pool.query(`select id from t where ${where.join(' and ')}`);", shown},
		{"await pool.query(\"select id from t where n = '\".concat(name, \"'\"));", shown},
		{"await pool.query(`select id from ${client.escapeIdentifier(name)} where n = '${name}'`);", shown},
		{"await pool.query(`select id from t where n = '${client.escapeIdentifier(name)}'`);", shown},
		{"const from = `from ${client.escapeIdentifier(name)}`; await pool.query(`select '${from}'`);", shown},
		{"let sql = 'select id from t'; sql += ' order by ' + stored(); await pool.query(sql);", contextual},
		{"const limit = req.body.limit as number; await pool.query(`select id from t limit ${limit}`);", shown},
		{"let sql = 'select id from t where n = '; sql += name; await pool.query(sql);", shown},
		{"let sql = \"select id from t where n = '\"; sql += client.escapeIdentifier(name); sql += \"'\"; await pool.query(sql);", contextual},
		{"const where = ['true']; const alias = where; alias.push(name); await pool.query(`select id from t where ${where.join(' and ')}`);", shown},
		{"const clause = name ? `where n = '${name}'` : ''; await pool.query(`select id from t ${clause}`);", shown},

		{"const where: string[] = []; const values = []; if (name) { values.push(name); where.push('n = $' + values.length); } const clause = where.length ? `where ${where.join(' and ')}` : ''; await pool.query(`select id from t ${clause}`, values);", quiet},
		{"const text = name ? stored() : 'select 1'; await pool.query(text);", quiet},
		{"const page = parseInt(name, 10); await pool.query(`select id from t limit ${page}`);", quiet},
		{"const page = +name; await pool.query('select id from t limit ' + page);", quiet},
		{"const kind = name === 'a' ? 'a' : 'b'; await pool.query(`select id from t where kind = '${kind}'`);", quiet},
		{"const table = client.escapeIdentifier(name); await pool.query(`select id from ${table}`);", quiet},
		{"const table = Client.prototype.escapeIdentifier(name); await pool.query(`select id from ${table}`);", quiet},
		{"let sql = 'select id from t'; const values = []; if (name) { values.push(name); sql += ` where n = $${values.length}`; } await pool.query(sql, values);", quiet},
		{"let sql = 'select id from t'; sql = sql + ' limit 5'; await pool.query(sql);", quiet},
		{"const where = ['true']; const values = []; if (name) { values.push(name); where.push(`n = $${values.length}`); } await pool.query(`select id from t where ${where.join(' and ')}`, values);", quiet},
		{"await pool.query(['select id', 'from t'].join(' '));", quiet},
		{"await pool.query('select id'.concat(' from t'));", quiet},
		{"let sql = 'select id from ' + stored(); sql = 'select 1'; await pool.query(sql);", quiet},

		// A declared type does not check what the request sends.
		{"const order = async (sort: 'asc' | 'desc') => { await pool.query(`select id from t order by id ${sort}`); }; await order(name as 'asc');", quiet},
		{"const order = async (sort: 'asc' | 'desc') => { sort = name as any; await pool.query(`select id from t order by id ${sort}`); };", shown},
		{"const find = async (id: number) => { await pool.query(`select id from t where id = ${id}`); };", shown},
		{"declare const lookalike: Pick<typeof import('pg'), 'escapeIdentifier'>; await pool.query(`select id from ${lookalike.escapeIdentifier(name)}`);", shown},

		{"await pool.query(`select count(*) from (${store('t').where('n', name).toQuery()}) as x`);", quiet},
		{"await pool.query(`select count(*) from (${store('t').orderBy(name).toQuery()}) as x`);", shown},
		{"await pool.query(`select count(*) from (${store('t').whereRaw(`n = '${name}'`).toQuery()}) as x`);", shown},
	} {
		project := testprogram.New(t, map[string]string{
			"main.ts":                             pgHandlerStart + test.body + " });",
			"node_modules/@types/pg/index.d.ts":   pgTypes,
			"node_modules/@types/pg/package.json": `{"name":"@types/pg","types":"index.d.ts"}`,
		})
		file := project.File(t, "main.ts")
		got := quiet
		context := &rule.Context{
			Scan: project.Engine.Scan, Program: project.Engine, Checker: project.Checker, File: file,
			Reporter: func(_ *rule.Context, report rule.Report) {
				got = shown
				if report.ContextualReason != "" {
					got = contextual
				}
			},
		}
		tsx.ForEachDescendant(file.AsNode(), func(node *ast.Node) {
			if ast.IsCallExpression(node) {
				registered.Node(context, node)
			}
		})
		if got != test.want {
			t.Errorf("%s: %q, want %q", test.body, got, test.want)
		}
	}
}
