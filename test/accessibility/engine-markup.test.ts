import assert from 'node:assert/strict';
import fs from 'node:fs';
import { registerHooks } from 'node:module';
import path from 'node:path';
import test from 'node:test';
import { scanMarkupInGo } from '../../lib/accessibility/engine-markup.js';
import { scanMarkupFiles } from '../../lib/accessibility/markup-files.js';
import { packagePath } from '../../lib/shared/package-root.js';
import { tempProject } from '../shared/temp-project.js';

const binary = packagePath('engine', 'bin', process.platform === 'win32' ? 'loadwise-engine.exe' : 'loadwise-engine');
const skip = !process.env.LOADWISE_ENGINE_BINARY && !fs.existsSync(binary) && 'Go engine is not built';

test('missing files and an unavailable Astro compiler preserve sibling coverage and notes', { skip }, (context) => {
  const hooks = registerHooks({
    resolve(specifier, options, nextResolve) {
      if (specifier === '@astrojs/compiler/sync') throw new Error('Astro compiler unavailable');
      return nextResolve(specifier, options);
    },
  });
  context.after(() => hooks.deregister());
  const root = tempProject(context, {
    'Card.vue': '<template><img src="x" /></template>',
    'Page.astro': '<img src="x" />',
    'Icon.svelte': '<img src="x" />',
  });
  const files = ['Missing.vue', 'Card.vue', 'Missing.svelte', 'Missing.astro', 'Page.astro', 'Icon.svelte'];
  const input = { roots: [], explicitFiles: files.map((file) => path.join(root, file)) };
  const notes: string[] = [];
  context.mock.method(console, 'error', (note: string) => {
    notes.push(note);
  });
  const expected = scanMarkupFiles(input);
  const expectedNotes = notes.splice(0);
  const actual = scanMarkupInGo(input, 'a11y');
  assert.equal(actual.scannedFiles, 2);
  assert.deepEqual(actual.skippedFiles, expected.skippedFiles);
  assert.equal(actual.skippedFiles?.at(-1)?.reason, 'Astro compiler could not parse the static template');
  assert.deepEqual(notes, expectedNotes);
  assert.deepEqual(
    actual.findings.map(({ file, ruleId }) => [path.basename(file ?? ''), ruleId]),
    [
      ['Card.vue', 'a11y-img-missing-alt'],
      ['Icon.svelte', 'a11y-img-missing-alt'],
    ],
  );
});

test('the Astro compiler handoff preserves UTF-16 columns after non-ASCII text', { skip }, (context) => {
  const text = 'Café 😀<img {src} /><img { alt } /><img {...props} />';
  const root = tempProject(context, { 'Page.astro': text });
  const result = scanMarkupInGo({ roots: [], explicitFiles: [path.join(root, 'Page.astro')] }, 'a11y');
  assert.deepEqual(
    result.findings.map(({ ruleId, column }) => [ruleId, column]),
    [['a11y-img-missing-alt', text.indexOf('<img') + 1]],
  );
});
