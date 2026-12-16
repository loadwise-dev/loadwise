import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import ts from 'typescript';
import { attachSiteFixes } from '../../lib/maintainability/cli/site-fix.js';
import { checkModernSyntax } from '../../lib/maintainability/quality/modern-syntax.js';
import { applyBulkFixes } from '../../lib/shared/fix.js';
import { tempProject } from '../shared/temp-project.js';

function declarations(root: string, file: string) {
  const text = fs.readFileSync(path.join(root, file), 'utf8');
  const source = ts.createSourceFile(file, text, ts.ScriptTarget.Latest, true);
  const findings = checkModernSyntax(source, file).filter(({ ruleId }) => ruleId === 'var-declaration');
  attachSiteFixes(findings, root, { comments: false });
  return findings;
}

test('preview and apply preserve a local variable’s initializer, comments and subsequent writes', (context) => {
  const file = 'counter.ts';
  const source = 'export function count() { var /* initial */ total = 0; return ++total; }\n';
  const root = tempProject(context, { [file]: source });
  const findings = declarations(root, file);
  assert.equal(findings.length, 1);
  assert.ok(findings[0].fix);
  assert.ok(!findings[0].fix.requiresReview);
  const preview = applyBulkFixes(findings, root, { dryRun: true, verifyTypes: false });
  assert.equal(preview.updates[0]?.after, source.replace('var', 'let'));
  assert.equal(fs.readFileSync(path.join(root, file), 'utf8'), source);
  assert.equal(applyBulkFixes(findings, root, { verifyTypes: false }).applied.length, 1);
  assert.equal(fs.readFileSync(path.join(root, file), 'utf8'), preview.updates[0].after);
  assert.deepEqual(declarations(root, file), []);
});

test('hoisting, rebinding, dynamic scope and generated JavaScript stay manual', (context) => {
  const cases = [
    'export var item = 1;',
    'export function read(item) { var item = 1; }',
    'export function read() { var item = item ?? 1; }',
    'export function read() { var item = first(); function first() { return item; } return item; }',
    'export function read() { var item = options.value; return item; }',
    'export function read() { var item = `count ${first()}`; function first() { return item; } }',
    'export function read() { var item = 1; if (ready) var item = 2; }',
    'export function read() { var item = 1; var { key: item } = input; }',
    'export function read() { var item = 1; function item() {} }',
    'export function read() { var item = 1; eval(code); }',
    'export function read() { observe(item); var item = 1; }',
    'export function read() { if (ready) { var item = 1; } return item; }',
    'export function read() { for (var item of list) use(item); }',
    'export function read() { var item = 1, count = 2; }',
    'export function read() { var item; }',
  ];
  const files = Object.fromEntries(cases.map((source, index) => [`case${index}.ts`, source]));
  files['module.mjs'] = 'export function read() { var item = 1; return item; }';
  const root = tempProject(context, files);
  for (const [file, source] of Object.entries(files)) {
    const findings = declarations(root, file);
    assert.ok(findings.length, source);
    assert.ok(
      findings.every(({ fix }) => !fix),
      source,
    );
  }
});
