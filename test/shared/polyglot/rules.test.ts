import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import { parseAllDocuments } from 'yaml';
import { packagePath, packageRoot } from '../../../lib/shared/package-root.js';
import { findAstGrepBinary } from '../../../lib/shared/system/ast-grep-binary.js';
import { nativeOnly } from '../optional-ast-grep.js';

type Fields = Record<string, unknown>;

function mapping(value: unknown): value is Fields {
  return value !== null && typeof value === 'object' && !Array.isArray(value);
}

function documents(directory: string): Map<string, Fields> {
  const results = new Map<string, Fields>();
  for (const name of fs.readdirSync(directory, { recursive: true, encoding: 'utf8' })) {
    if (!/\.ya?ml$/.test(name)) continue;
    const file = path.join(directory, name);
    for (const document of parseAllDocuments(fs.readFileSync(file, 'utf8'))) {
      assert.deepEqual(document.errors, [], file);
      const value: unknown = document.toJS();
      assert.ok(mapping(value) && typeof value.id === 'string', file);
      assert.ok(!results.has(value.id), `Duplicate ${value.id} in ${directory}`);
      results.set(value.id, value);
    }
  }
  return results;
}

function enclosingDeclaration(value: unknown): boolean {
  if (!mapping(value)) return false;
  if (
    typeof value.kind === 'string' &&
    /^(?:class|method|function)(?:_declaration|_definition|_item)?$/.test(value.kind)
  ) {
    return true;
  }
  return [value.all, value.any].some((group) => Array.isArray(group) && group.some(enclosingDeclaration));
}

function broadChildExclusion(value: unknown): boolean {
  if (!mapping(value)) return false;
  const child = mapping(value.not) && value.not.has;
  if (
    mapping(child) &&
    typeof child.kind === 'string' &&
    Object.keys(child).every((key) => key === 'kind' || key === 'stopBy')
  ) {
    return true;
  }
  return Array.isArray(value.all) && value.all.some(broadChildExclusion);
}

function excludesWholeDeclaration(value: unknown): boolean {
  if (Array.isArray(value)) return value.some(excludesWholeDeclaration);
  if (!mapping(value)) return false;
  if (enclosingDeclaration(value.inside) && broadChildExclusion(value.inside)) return true;
  return Object.values(value).some(excludesWholeDeclaration);
}

test('polyglot lint catches broad enclosing exclusions and allows qualified child checks', () => {
  const not = { has: { kind: 'delegation_specifier' } };
  assert.ok(excludesWholeDeclaration({ inside: { kind: 'class_declaration', not } }));
  assert.ok(excludesWholeDeclaration({ inside: { all: [{ kind: 'function_definition' }, { not }] } }));
  assert.ok(
    !excludesWholeDeclaration({ inside: { kind: 'class', not: { has: { kind: 'method', pattern: '$NAME' } } } }),
  );
});

const packs = [
  { name: 'shared', rules: 'shared-rules', config: 'performance' },
  { name: 'performance', rules: 'performance/rules', config: 'performance' },
  { name: 'reliability', rules: 'reliability/rules', config: 'reliability' },
];

for (const pack of packs) {
  const directory = packagePath('test/shared/polyglot', pack.name);
  const fixtures = documents(directory);
  test(`${pack.name} rules have positive, negative and structural cases`, () => {
    const rules = documents(packagePath('polyglot', pack.rules));
    assert.deepEqual(new Set(fixtures.keys()), new Set(rules.keys()));
    for (const [id, rule] of rules) {
      assert.ok(
        !excludesWholeDeclaration(rule),
        `${id} excludes enclosing declarations by child kind alone. Narrow the condition.`,
      );
      const fixture = fixtures.get(id);
      assert.ok(fixture && Array.isArray(fixture.valid) && Array.isArray(fixture.invalid), id);
      const cases = [...fixture.valid, ...fixture.invalid];
      assert.ok(fixture.valid.length && fixture.invalid.length, `${id} needs matching and clean cases`);
      assert.ok(
        cases.every((source) => typeof source === 'string' && source.trim()),
        id,
      );
      assert.ok(new Set(cases.map((source) => source.trim())).size >= 3, `${id} needs a distinct structural edge case`);
    }
  });

  test(`ast-grep test verifies ${pack.name} rules`, nativeOnly, async () => {
    const binary = findAstGrepBinary(packageRoot);
    assert.ok(binary);
    const config = packagePath('polyglot', pack.config, 'sgconfig.yml');
    const ruleTestTimeoutMs = 60_000;
    const result = spawnSync(
      binary,
      ['test', '--config', config, '--test-dir', directory, '--skip-snapshot-tests', '--color', 'never'],
      {
        encoding: 'utf8',
        timeout: ruleTestTimeoutMs,
        windowsHide: true,
      },
    );
    if (result.error) throw result.error;
    assert.equal(result.status, 0, result.stdout + result.stderr);
    const passed = result.stdout.match(/^PASS /gm) ?? [];
    assert.equal(passed.length, fixtures.size, result.stdout);
  });
}
