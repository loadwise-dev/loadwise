// path-traversal: a path joined onto a fixed root and checked with `path.relative(root, target)` is
// contained, including through `var` reassignment, loose equality, nested callbacks and fixed segments
// appended afterwards. A bare `startsWith(root)` still admits sibling directories.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { lintBothWays, stubs } from './helpers.js';
import type { LocatedFinding } from '../types/security.js';

const ruleId = 'path-traversal';

function findingLines(body: string) {
  const source = [
    "import express from 'express';",
    "import path from 'node:path';",
    "import fs from 'node:fs';",
    'var webroot = process.cwd();',
    'webroot = path.resolve(webroot);',
    'const app = express();',
    `app.get('/files/:name', (req, res) => {`,
    body,
    '});',
  ].join('\n');
  return lintBothWays(source, stubs.express)
    .typed.filter((finding: LocatedFinding) => finding.ruleId === ruleId)
    .map((finding: LocatedFinding) => finding.line);
}

const joined = ['var pathname = req.params.name;', 'pathname = path.join(webroot, pathname);'];
const relative = 'var relative = path.relative(webroot, pathname);';
const separatorGuard = "if (relative.startsWith('..' + path.sep) || relative == '..') { return res.sendStatus(404); }";
const nestedReads = [
  'fs.stat(pathname, () => {',
  "  var indexpath = path.join(pathname, 'index.html');",
  '  fs.stat(indexpath, () => { fs.readdir(pathname, () => {}); });',
  '});',
];

test('a relative-path check against the root contains the joined path and paths built on it in callbacks', () => {
  assert.deepEqual(findingLines([...joined, relative, separatorGuard, ...nestedReads].join('\n')), []);
  assert.deepEqual(findingLines([...joined, relative, ...nestedReads].join('\n')), [11, 13, 13]);
});

test("rejecting any relative path that starts with '..' is enough on its own", () => {
  const body = [
    'const target = path.join(webroot, req.params.name);',
    "if (path.relative(webroot, target).startsWith('..')) return res.sendStatus(404);",
    'fs.readFileSync(target);',
  ].join('\n');
  assert.deepEqual(findingLines(body), []);
});

test('a resolved path also needs an absolute-path rejection', () => {
  const resolved = [
    'const target = path.resolve(webroot, req.params.name);',
    'const rel = path.relative(webroot, target);',
    "if (rel.startsWith('..')) return res.sendStatus(404);",
  ];
  assert.deepEqual(findingLines([...resolved, 'fs.readFileSync(target);'].join('\n')), [11]);
  const withAbsolute = [
    ...resolved,
    'if (path.isAbsolute(rel)) return res.sendStatus(404);',
    'fs.readFileSync(target);',
  ];
  assert.deepEqual(findingLines(withAbsolute.join('\n')), []);
});

test('incomplete or misplaced checks still report', () => {
  const read = 'fs.readFileSync(pathname);';
  // A prefix check without a trailing separator admits sibling directories.
  const siblingPrefix = [
    'var filename = path.normalize(path.join(webroot, req.params.name));',
    'if (filename.startsWith(webroot) && fs.existsSync(filename)) fs.readFileSync(filename);',
  ];
  assert.deepEqual(findingLines(siblingPrefix.join('\n')), [9]);
  // `'..' + sep` alone lets a bare '..' through.
  const separatorOnly = [...joined, relative, "if (relative.startsWith('..' + path.sep)) return;", read];
  assert.deepEqual(findingLines(separatorOnly.join('\n')), [12]);
  // A write after the join replaces the checked value.
  const rewritten = [...joined, relative, separatorGuard, 'pathname = req.params.name;', read];
  assert.deepEqual(findingLines(rewritten.join('\n')), [13]);
  // The relative path was taken before the join, from the raw request value.
  const early = [
    'var pathname = req.params.name;',
    relative,
    'pathname = path.join(webroot, pathname);',
    separatorGuard,
    read,
  ];
  assert.deepEqual(findingLines(early.join('\n')), [12]);
  // A segment appended after the check can climb back out.
  const climbing = [...joined, relative, separatorGuard, "fs.readFileSync(path.join(pathname, '../secret'));"];
  assert.deepEqual(findingLines(climbing.join('\n')), [12]);
});

test('a self-referencing binding in the check does not crash and does not contain the path', () => {
  const body = [
    'const target = path.join(webroot, req.params.name);',
    'var x = x;',
    "if (x?.startsWith('..')) return;",
    'fs.readFileSync(target);',
  ].join('\n');
  assert.deepEqual(findingLines(body), [11]);
});

test('a path derived before the join does not inherit the later check', () => {
  const body = [
    'let target = req.params.name;',
    "const stale = path.join(target, 'index.html');",
    'target = path.join(webroot, target);',
    'const rel = path.relative(webroot, target);',
    "if (rel.startsWith('..')) return;",
    'fs.readFileSync(stale);',
  ].join('\n');
  assert.deepEqual(findingLines(body), [13]);
});

test('an immutable copy of the checked target stays contained', () => {
  const body = [
    'const target = path.join(webroot, req.params.name);',
    'const relative = path.relative(webroot, target);',
    "if (relative.startsWith('..')) return;",
    'const copy = target;',
    'fs.readFileSync(copy);',
  ].join('\n');
  assert.deepEqual(findingLines(body), []);
});
