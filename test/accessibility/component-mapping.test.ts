import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import type { TestContext } from 'node:test';
import { loadConfig } from '../../lib/shared/config.js';
import { tempDirectory } from '../shared/temp-project.js';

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
