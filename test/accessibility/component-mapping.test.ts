import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import type { TestContext } from 'node:test';
import ts from 'typescript';
import { analyzeFile } from '../../lib/accessibility/analyze.js';
import { loadConfig } from '../../lib/shared/config.js';
import type { Finding, RulePolicy } from '../../lib/shared/types.js';
import { withProgram } from '../performance/helpers.js';
import { tempDirectory } from '../shared/temp-project.js';

function ruleIdsFor(source: string, components?: Record<string, string>): string[] {
  const policy: RulePolicy | undefined = components && { accessibility: { components } };
  let findings: Finding[] = [];
  withProgram(
    '',
    { 'Page.tsx': source },
    (program) => {
      const file = program.getSourceFiles?.().find((entry) => path.basename(entry.fileName) === 'Page.tsx');
      assert.ok(file);
      findings = analyzeFile(program, file, policy);
    },
    { jsx: ts.JsxEmit.Preserve },
  );
  return findings.map(({ ruleId }) => ruleId);
}

function configError(context: TestContext, accessibility: unknown): string {
  const root = tempDirectory(context, 'loadwise-a11y-components-');
  fs.writeFileSync(path.join(root, 'loadwise.config.json'), JSON.stringify({ accessibility }));
  try {
    loadConfig({ directory: root });
  } catch (error) {
    return error instanceof Error ? error.message : String(error);
  }
  return '';
}

test('a mapped component is read as its native element and its props as attributes', () => {
  const components = { Image: 'img' };
  assert.deepEqual(ruleIdsFor('export const view = <Image src="a.png" />;', components), ['a11y-img-missing-alt']);
  assert.deepEqual(ruleIdsFor('export const view = <Image src="a.png" alt="Logo" />;', components), []);
});

test('a dotted component name maps too', () => {
  const components = { 'UI.Image': 'img' };
  assert.deepEqual(ruleIdsFor('export const view = <UI.Image src="a.png" />;', components), ['a11y-img-missing-alt']);
});

test('a component without a mapping is not reported', () => {
  assert.deepEqual(ruleIdsFor('export const view = <Image src="a.png" />;', { Picture: 'img' }), []);
  assert.deepEqual(ruleIdsFor('export const view = <Image src="a.png" />;'), []);
});

test('a mapped button component is checked for an accessible name', () => {
  assert.deepEqual(ruleIdsFor('export const view = <Button onClick={go} />;', { Button: 'button' }), [
    'a11y-button-missing-name',
  ]);
});

test('invalid component mappings are config errors', (context) => {
  assert.match(configError(context, { components: { Image: 'IMG' } }), /accessibility\.components\.Image must be/);
  assert.match(configError(context, { components: { Image: 5 } }), /accessibility\.components\.Image must be/);
  assert.match(configError(context, { components: { 'bad name': 'img' } }), /key "bad name"/);
  assert.match(configError(context, { components: ['img'] }), /accessibility\.components must be an object/);
  assert.match(configError(context, { componets: {} }), /unknown key "componets" in accessibility/);
  assert.match(configError(context, 'img'), /accessibility must be an object/);
  assert.equal(configError(context, { components: { Image: 'img', 'UI.Button': 'button' } }), '');
});

test('an unknown top-level key still suggests the accessibility section', (context) => {
  const root = tempDirectory(context, 'loadwise-a11y-components-');
  fs.writeFileSync(path.join(root, 'loadwise.config.json'), JSON.stringify({ accesibility: {} }));
  assert.throws(() => loadConfig({ directory: root }), /Did you mean "accessibility"/);
});
