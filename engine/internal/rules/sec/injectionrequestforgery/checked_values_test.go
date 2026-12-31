package injectionrequestforgery

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/requestforgerycollection"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// reportsOf lists the contextual reasons of what the check reports on every call of the handler.
func reportsOf(t *testing.T, declarations string, body string, check model.SecurityCheck) []string {
	t.Helper()
	project := testprogram.New(t, map[string]string{"main.ts": `import express from 'express';
import fs from 'node:fs';
import path from 'node:path';
import mysql from 'mysql2/promise';
const app = express();
const db = mysql.createPool({});
` + declarations + `
app.get('/item', async (req, res) => { const name = req.query.name as string; ` + body + ` });`})
	file := project.File(t, "main.ts")
	reasons := []string{}
	context := securityContextOf(&rule.Context{
		Scan: project.Engine.Scan, Program: project.Engine, Checker: project.Checker, File: file,
		Reporter: func(_ *rule.Context, report rule.Report) { reasons = append(reasons, report.ContextualReason) },
	})
	tsx.ForEachDescendant(file.AsNode(), func(node *ast.Node) {
		if ast.IsCallExpression(node) {
			check(node, context)
		}
	})
	return reasons
}

func TestPathsKeptBelowADirectory(t *testing.T) {
	const declarations = "const ROOT = path.resolve('/srv'); declare const plugin: { scripts: Record<string, string> };"
	const gated = requestforgerycollection.CollectionGateReason
	for body, want := range map[string][]string{
		"if (name.includes('..')) return; fs.readFileSync(path.join(ROOT, name));":                                                                     {},
		"if (name.indexOf('..') !== -1) return; fs.readFileSync(path.join(ROOT, name));":                                                               {},
		"const full = path.join(ROOT, name); if (name.indexOf('..') < 0) fs.readFileSync(full);":                                                       {},
		"const full = fs.realpathSync(path.resolve(ROOT, name)); if (!full.startsWith('/srv/')) return; fs.unlinkSync(full);":                          {},
		"const full = fs.realpathSync(path.join(ROOT, name)); if (!full.startsWith(ROOT + path.sep)) return; fs.unlinkSync(full);":                     {},
		"const script = plugin.scripts[name]; if (!script) return; fs.readFileSync(path.join(ROOT, name));":                                            {gated},
		"fs.readFileSync(path.join(ROOT, name));":                                                                                                      {""},
		"const full = fs.realpathSync(path.resolve(ROOT, name)); if (full.startsWith('/srv/')) return; fs.unlinkSync(full);":                           {""},
		"const full = fs.realpathSync(path.resolve(ROOT, name)); if (full !== ROOT && !full.startsWith(ROOT + path.sep)) return; fs.unlinkSync(full);": {},
		"const full = fs.realpathSync(path.resolve(ROOT, name)); fs.unlinkSync(full); if (!full.startsWith('/srv/')) return;":                          {""},
		"if (!name.includes('..')) return; fs.readFileSync(path.join(ROOT, name));":                                                                    {""},
		"if (name.indexOf('..') > 0) return; fs.readFileSync(path.join(ROOT, name));":                                                                  {""},
		"if (name.includes('../')) return; fs.readFileSync(path.join(ROOT, name));":                                                                    {""},
		"if (name.includes('..')) return; fs.readFileSync(path.resolve(ROOT, name));":                                                                  {""},
		"if (name.includes('..')) return; fs.readFileSync(path.join(ROOT, `${name}.txt`));":                                                            {""},
		"if (name.includes('..')) return; fs.readFileSync(path.join(req.query.root as string, name));":                                                 {""},
		"if (name.includes('..')) return; fs.readFileSync(path.join(ROOT, name, req.query.leaf as string));":                                           {""},
		"const full = fs.realpathSync(path.resolve(ROOT, name)); if (!full.startsWith(ROOT)) return; fs.unlinkSync(full);":                             {""},
		"const full = fs.realpathSync(path.resolve(ROOT, name)); if (!full.startsWith('/')) return; fs.unlinkSync(full);":                              {""},
		"const script = plugin.scripts[name]; if (script) return; fs.readFileSync(path.join(ROOT, name));":                                             {""},

		"fs.readFileSync(path.join(ROOT, name.replace(/\\.\\./g, '')));":                                {},
		"const clean = name.replaceAll('..', ''); fs.readFileSync(path.join(ROOT, clean));":             {},
		"fs.readFileSync(path.join(ROOT, path.normalize('/' + name)));":                                 {},
		"fs.readFileSync(path.join(ROOT, path.join('/', name)));":                                       {},
		"fs.readFileSync(path.join(ROOT, name.replace(/[^a-z0-9_-]/gi, '')));":                          {},
		"fs.readFileSync(path.join(ROOT, name.replace('../', '')));":                                    {""},
		"fs.readFileSync(path.join(ROOT, name.replace('..', '')));":                                     {""},
		"fs.readFileSync(path.join(ROOT, name.replace(/\\.\\.\\//g, '')));":                             {""},
		"fs.readFileSync(path.join(ROOT, name.replace(/\\.\\./, '')));":                                 {""},
		"fs.readFileSync(path.join(ROOT, name.replace(/\\.\\./g, '.')));":                               {""},
		"fs.readFileSync(path.join(ROOT, path.normalize(name)));":                                       {""},
		"fs.readFileSync(path.join(ROOT, path.normalize(name).replace(/^(\\.\\.(\\/|\\\\|$))+/, '')));": {""},
		"fs.readFileSync(path.resolve(ROOT, name.replace(/\\.\\./g, '')));":                             {""},
		"fs.readFileSync(path.join(ROOT, decodeURIComponent(name.replace(/\\.\\./g, ''))));":            {""},
		"fs.readFileSync(path.join(ROOT, name.replace(/[^a-z0-9_.-]/gi, '')));":                         {""},
	} {
		got := reportsOf(t, declarations, body, CheckFilePath)
		if !slices.Equal(got, want) {
			t.Errorf("%s: reasons %q, want %q", body, got, want)
		}
	}
}

func TestSqlNamesCheckedAgainstTheKeysOfAFixedObject(t *testing.T) {
	const query = " await db.query(`select id from item order by ${name}`);"
	const fixed = "const COLUMNS = { name: 1, age: 1 };"
	for _, test := range []struct {
		declarations, body string
		want               int
	}{
		{fixed, "if (!(name in COLUMNS)) return;" + query, 0},
		{fixed, "if (!Object.keys(COLUMNS).includes(name)) return;" + query, 0},
		{fixed, "if (!Object.hasOwn(COLUMNS, name)) return;" + query, 0},
		{fixed, "if (COLUMNS.hasOwnProperty(name)) {" + query + " }", 0},
		{fixed, query, 1},
		{fixed, "if (name in COLUMNS) return;" + query, 1},
		{fixed, "if (!Object.values(COLUMNS).includes(name)) return;" + query, 1},
		{fixed + " COLUMNS[process.argv[2]] = 1;", "if (!(name in COLUMNS)) return;" + query, 1},
		{"const COLUMNS = { ...load() };", "if (!(name in COLUMNS)) return;" + query, 1},
		{"", "const COLUMNS = req.body; if (!(name in COLUMNS)) return;" + query, 1},
	} {
		if got := reportsOf(t, test.declarations, test.body, check); len(got) != test.want {
			t.Errorf("%s %s: %d reports, want %d", test.declarations, test.body, len(got), test.want)
		}
	}
}
