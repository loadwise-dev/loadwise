// regex-from-input: request text compiled as a pattern by RegExp, string pattern methods or
// `$regex`. Escaped input, literal patterns, non-string receivers and RE2 are silent.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { spawnSync } from 'node:child_process';
import { lintBothWays, lintWithoutTypes, parseSecReport, stubs } from './helpers.js';
import type { Finding } from '../../lib/shared/types.js';
import { reviewFirstOptInConfig } from '../shared/show-review-first.js';

const ruleId = 'regex-from-input';
const cli = path.resolve(import.meta.dirname, '../../bin/loadwise.js');

function route(...body: string[]) {
  return [
    "import express from 'express';",
    'declare const users: { find(filter: object): unknown };',
    'declare const RE2: new (pattern: string) => RegExp;',
    'declare function escapeRegExp(text: string): string;',
    'const app = express();',
    "app.get('/search', (req, res) => {",
    ...body,
    '});',
  ].join('\n');
}

function regexLines(source: string) {
  const { typed } = lintBothWays(source, stubs.express);
  return typed.filter((finding: Finding) => finding.ruleId === ruleId).map((finding: Finding) => finding.line);
}

test('request text compiled by RegExp, string pattern methods and $regex is reported', () => {
  const source = route(
    "const pattern = new RegExp(req.query.q, 'i');",
    'const term = req.body.term;',
    'RegExp(`^${term}`);',
    "'title'.match(req.body.term);",
    "const title: string = 'x';\ntitle.search(req.body.term);",
    "users.find({ name: { $regex: req.query.q, $options: 'i' } });",
  );
  assert.deepEqual(regexLines(source), [7, 9, 10, 12, 13]);
  assert.equal(
    lintWithoutTypes(source, stubs.express)[0].message,
    'This regular expression is built from `req.query.q`; a crafted pattern can block the event loop (ReDoS) or match more than intended. Escape the input before building the pattern or use a literal comparison.',
  );
});

test('escaped input, literal patterns, RE2 and non-string receivers are silent', () => {
  const source = route(
    "const escaped = req.query.q.replace(/[.*+?^${}()|[\\]\\\\]/g, '\\\\$&');",
    "new RegExp(escaped, 'i');",
    'new RegExp(escapeRegExp(req.query.q));',
    "new RegExp('^[a-z]+$').test(req.query.q);",
    'new RE2(req.query.q);',
    'const router = { match(path: string) {} };\nrouter.match(req.body.path);',
    "users.find({ name: { $regex: '^admin' } });",
  );
  assert.deepEqual(regexLines(source), []);
});

test('a request value reaching a search helper is reported in the helper', () => {
  const source = [
    "import express from 'express';",
    "function matcher(term: string) { return new RegExp(term, 'i'); }",
    'const app = express();',
    "app.get('/x', (req, res) => res.send(matcher(req.query.q)));",
  ].join('\n');
  assert.deepEqual(regexLines(source), [2]);
});

test('bracket-notation calls, string | RegExp patterns and computed $regex keys are reported', () => {
  const source = route(
    "const title: string = 'x';",
    "title['search'](req.body.term);",
    'const pattern: string | RegExp = req.query.q;',
    "'title'.search(pattern);",
    "users.find({ name: { ['$regex']: req.query.q } });",
    'const known: RegExp = /a/;',
    "'title'.search(known);",
  );
  assert.deepEqual(regexLines(source), [8, 10, 11]);
});

test('the escaping fix turns a pattern search into a literal match, so it needs review', (context) => {
  const source = route("const pattern = new RegExp(req.query.q, 'i');", 'res.send(pattern.source);');
  const directory = fs.mkdtempSync(path.join(os.tmpdir(), 'loadwise-regex-fix-'));
  context.after(() => fs.rmSync(directory, { recursive: true, force: true, maxRetries: 3 }));
  const files = {
    ...stubs.express,
    'tsconfig.json': '{"files":["app.ts"]}',
    'loadwise.config.json': reviewFirstOptInConfig,
    'app.ts': source,
  };
  for (const [name, content] of Object.entries(files)) {
    const file = path.join(directory, name);
    fs.mkdirSync(path.dirname(file), { recursive: true });
    fs.writeFileSync(file, content);
  }
  const run = (...args: string[]) => {
    const result = spawnSync(process.execPath, [cli, 'sec', ...args], { cwd: directory, encoding: 'utf8' });
    assert.ifError(result.error);
    return result;
  };
  const finding = parseSecReport(run('--json').stdout).findings.find((entry) => entry.ruleId === ruleId);
  assert.ok(finding?.fix && finding.id);
  assert.equal(finding.fix.requiresReview, true);
  assert.match(finding.fix.note ?? '', /literal match/);
  const bulk = run('--fix', '--yes');
  assert.equal(bulk.status, 0, bulk.stderr);
  assert.equal(fs.readFileSync(path.join(directory, 'app.ts'), 'utf8'), source);
  const single = run('--fix', '--only', finding.id);
  assert.equal(single.status, 0, single.stderr);
  const fixedSource = fs.readFileSync(path.join(directory, 'app.ts'), 'utf8');
  assert.match(fixedSource, /new RegExp\(String\(req\.query\.q\)\.replace\(/);
  assert.match(fixedSource, /Loadwise regex-from-input: The input is escaped, so it matches as literal/);
});

test('recognizes RegExp.escape and equivalent replaceAll/reordered escapes, while rejecting shadowed or incomplete forms', () => {
  const regExpEscapeTypes = { 'regexp-escape.d.ts': 'interface RegExpConstructor { escape(text: string): string }' };
  const safe = route(
    'new RegExp(RegExp.escape(req.query.q));',
    "new RegExp(String(req.query.q).replaceAll(/[\\\\^$.*+?()[\\]{}|]/g, '\\\\$&'));",
  );
  const { typed: safeFindings } = lintBothWays(safe, { ...stubs.express, ...regExpEscapeTypes });
  assert.deepEqual(
    safeFindings.filter((finding: Finding) => finding.ruleId === ruleId).map((finding: Finding) => finding.line),
    [],
  );

  const shadowed = route('const RegExp = { escape: (s: string) => s };', "'title'.match(RegExp.escape(req.query.q));");
  assert.deepEqual(regexLines(shadowed), [8]);

  const incomplete = route(
    "new RegExp(String(req.query.q).replace(/[.*+?]/g, '\\\\$&'));",
    "new RegExp(String(req.query.q).replace(/[.*+?^${}()|[\\]\\\\]/gy, '\\\\$&'));",
    "new RegExp(String(req.query.q).replace(/[.*+?^${}()|[\\]\\\\][a]/g, '\\\\$&'));",
  );
  assert.deepEqual(regexLines(incomplete), [7, 8, 9]);
});

test('escape-string-regexp, lodash and es-toolkit escapes are silent, a local look-alike that returns its input is not', () => {
  const imports = [
    "import escapeStringRegexp from 'escape-string-regexp';",
    "import escapeRegExpPackage from 'lodash.escaperegexp';",
    "import _ from 'lodash';",
    "import { escapeRegExp as escapeEs } from 'lodash-es';",
    "import escapeFromPath from 'lodash/escapeRegExp';",
    "import { escapeRegExp as escapeToolkit } from 'es-toolkit';",
    "const escapeRequired = require('escape-string-regexp');",
  ];
  const safe = [
    ...imports,
    "import express from 'express';",
    'const app = express();',
    "app.get('/search', (req, res) => {",
    "  new RegExp(escapeStringRegexp(req.query.q), 'i');",
    '  new RegExp(escapeRegExpPackage(req.query.q));',
    '  new RegExp(`^${_.escapeRegExp(req.query.q)}$`);',
    '  new RegExp(escapeEs(req.query.q));',
    '  new RegExp(escapeFromPath(req.query.q));',
    '  new RegExp(escapeToolkit(req.query.q));',
    '  new RegExp(escapeRequired(req.query.q));',
    '});',
  ].join('\n');
  assert.deepEqual(regexLines(safe), []);
  const lookAlike = route(
    'const escapeStringRegexp = (text: string) => text;',
    "new RegExp(escapeStringRegexp(req.query.q), 'i');",
  );
  assert.deepEqual(regexLines(lookAlike), [8]);
});

test('an untyped request value used as the receiver of a pattern method is a string receiver', () => {
  const source = route(
    'const index: any = res;',
    'req.body.text.match(req.query.pattern);',
    'index.search(req.query.pattern);',
    'const text = req.body.text;\ntext.search(req.query.pattern);',
  );
  assert.deepEqual(regexLines(source), [8, 11]);
  assert.deepEqual(
    lintWithoutTypes(source, stubs.express)
      .filter((finding: Finding) => finding.ruleId === ruleId)
      .map((finding: Finding) => finding.line),
    [8, 11],
  );
});
