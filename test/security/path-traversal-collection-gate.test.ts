// path-traversal: a root-equality exemption in the containment guard, and membership in a collection
// the request does not supply.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { lintBothWays, stubs } from './helpers.js';
import type { LocatedFinding } from '../types/security.js';

const ruleId = 'path-traversal';

function findings(body: string, preamble = '') {
  const source = [
    "import express from 'express';",
    "import { resolve, join, sep } from 'node:path';",
    "import fs from 'node:fs/promises';",
    preamble,
    'const app = express();',
    `app.get('/files/:name', async (req, res) => { ${body} });`,
  ].join('\n');
  return lintBothWays(source, stubs.express).typed.filter((finding: LocatedFinding) => finding.ruleId === ruleId);
}

const confined = ['const base = resolve(process.env.UPLOADS!);', 'const filePath = resolve(base, req.params.name);'];
const read = 'await fs.readFile(filePath);';

test('a path equal to the root, or inside it, passes the confinement guard', () => {
  const guard = 'if (filePath !== base && !filePath.startsWith(base + sep)) return;';
  assert.equal(findings([...confined, guard, read].join('\n')).length, 0);
  assert.equal(
    findings([...confined, 'if (!(filePath === base || filePath.startsWith(base + sep))) return;', read].join('\n'))
      .length,
    0,
  );
});

test('a root-equality check alone, or with an unrelated second check, does not confine', () => {
  assert.equal(findings([...confined, 'if (filePath !== base) return;', read].join('\n')).length, 0);
  assert.equal(
    findings([...confined, 'if (filePath !== base && !filePath.endsWith(".png")) return;', read].join('\n')).length,
    1,
  );
  assert.equal(
    findings([...confined, 'if (filePath === base || !filePath.endsWith(".png")) return;', read].join('\n')).length,
    1,
  );
  assert.equal(findings([...confined, read].join('\n')).length, 1);
});

const registry = 'const registered = { css: ["a.css", "b.css"] as string[] };';
const served = "const target = join('/srv/plugin', name); await fs.readFile(target);";

test('a name found in a collection the request does not supply keeps the finding with a reason', () => {
  for (const guard of [
    'if (registered.css.includes(name) === false) return;',
    'if (!registered.css.includes(name)) return;',
  ]) {
    const [finding, ...rest] = findings(['const name = req.params.name;', guard, served].join('\n'), registry);
    assert.equal(rest.length, 0, guard);
    assert.match(finding.contextualReason ?? '', /collection the request does not supply/, guard);
  }
  const [inline] = findings(
    [
      'const name = req.params.name;',
      'if (registered.css.includes(name)) { await fs.readFile(join("/srv", name)); }',
    ].join('\n'),
    registry,
  );
  assert.match(inline.contextualReason ?? '', /collection the request does not supply/);
});

test('a collection from the request, a check on another value, or no exit keeps the finding plain', () => {
  const cases = [
    ['const name = req.params.name;', 'if (req.body.list.includes(name) === false) return;', served],
    ['const name = req.params.name;', 'if (registered.css.includes("x") === false) return;', served],
    ['const name = req.params.name;', 'if (registered.css.includes(name) === false) console.log("no");', served],
    ['const name = req.params.name;', served],
  ];
  for (const lines of cases) {
    const [finding] = findings(lines.join('\n'), registry);
    assert.ok(finding, lines.join(' '));
    assert.equal(finding.contextualReason, undefined, lines.join(' '));
  }
});
