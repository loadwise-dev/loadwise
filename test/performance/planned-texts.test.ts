import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import ts from 'typescript';
import { tempDirectory } from '../shared/temp-project.js';
import {
  cacheFileText,
  canonicalFileName,
  decodeSourceBuffer,
  preReadSourceTexts,
} from '../../lib/performance/probe-caches.js';
import { planConfigBatches } from '../../lib/performance/program-batches.js';
import { ComponentScripts } from '../../lib/shared/analysis/component-scripts.js';
import type { SkippedFile } from '../../lib/shared/types.js';

const utf16 = (text: string) => Buffer.from(text, 'utf16le');
const swapped = (buffer: Buffer) => {
  const copy = Buffer.from(buffer);
  for (let index = 0; index + 1 < copy.length; index += 2)
    [copy[index], copy[index + 1]] = [copy[index + 1], copy[index]];
  return copy;
};
const encodings: Record<string, Buffer> = {
  'plain.ts': Buffer.from("import helmet from 'helmet';\n"),
  'bom.ts': Buffer.concat([Buffer.from([0xef, 0xbb, 0xbf]), Buffer.from('app.use(new ValidationPipe());\n')]),
  'le.ts': Buffer.concat([Buffer.from([0xff, 0xfe]), utf16("import 'express-rate-limit';\n")]),
  'be.ts': Buffer.concat([Buffer.from([0xfe, 0xff]), swapped(utf16('const options = { toJSON: true };\n'))]),
  'be-odd.ts': Buffer.concat([Buffer.from([0xfe, 0xff]), swapped(utf16('x')), Buffer.from([0x41])]),
  'empty.ts': Buffer.alloc(0),
  'half-bom.ts': Buffer.from([0xfe]),
  'invalid.ts': Buffer.from([0x63, 0xff, 0xc3, 0x28, 0x0a]),
  'plain-two.ts': Buffer.from('export const value = 1;\n'),
};

function project(context: test.TestContext) {
  const root = tempDirectory(context, 'loadwise-planned-texts-');
  for (const [name, bytes] of Object.entries(encodings)) fs.writeFileSync(path.join(root, name), bytes);
  // A folder named like a source cannot be read, and a listed file can be missing.
  fs.mkdirSync(path.join(root, 'folder.ts'));
  fs.writeFileSync(path.join(root, 'App.vue'), '<script setup lang="ts">\nimport helmet from "helmet";\n</script>\n');
  const files = [...Object.keys(encodings), 'folder.ts', 'missing.ts', 'App.vue'].map((name) => path.join(root, name));
  return { root, files };
}

test('pre-read text is what ts.sys.readFile returns for every byte order mark and encoding', async (context) => {
  const { files } = project(context);
  const texts = new Map<string, string | undefined>();
  await preReadSourceTexts(files, texts);
  for (const file of files) {
    const expected = ts.sys.readFile(file);
    const key = canonicalFileName(path.resolve(file));
    if (expected === undefined) assert.equal(texts.has(key), false, file);
    else assert.equal(texts.get(key), expected, file);
  }
  for (const bytes of Object.values(encodings)) {
    const file = files[0];
    fs.writeFileSync(file, bytes);
    assert.equal(decodeSourceBuffer(fs.readFileSync(file)), ts.sys.readFile(file));
  }
});

test('batch planning with pre-read texts keeps readers, failed reads and notes unchanged', async (context) => {
  const { files } = project(context);
  async function plan(preRead: boolean) {
    const skippedFiles: SkippedFile[] = [];
    const components = new ComponentScripts(skippedFiles, canonicalFileName);
    const texts = new Map<string, string | undefined>();
    if (preRead) await preReadSourceTexts(files, texts);
    const read = (file: string) => ts.sys.readFile(file);
    const reads: string[] = [];
    const reader = components.reader(
      cacheFileText((file) => {
        reads.push(path.basename(file));
        return read(file);
      }, texts),
    );
    const selected = components.select(
      files,
      () => true,
      () => true,
    );
    const result = planConfigBatches({
      roots: selected.roots,
      inputs: selected.inputs,
      allInputs: new Set(selected.inputs),
      configName: 'tsconfig.json',
      packageOf: () => '.',
      readFile: reader,
      sizeOf: () => 1,
      limit: 2,
    });
    return {
      batches: result.batches,
      retainedFacts: [...result.retainedFacts].sort(),
      notes: result.notes,
      skippedFiles,
      texts: selected.inputs.map(reader),
      reads,
    };
  }
  const direct = await plan(false);
  const preRead = await plan(true);
  assert.deepEqual(preRead.batches, direct.batches);
  assert.deepEqual(preRead.retainedFacts, direct.retainedFacts);
  assert.deepEqual(preRead.notes, direct.notes);
  assert.deepEqual(preRead.skippedFiles, direct.skippedFiles);
  assert.deepEqual(preRead.texts, direct.texts);
  assert.ok(direct.retainedFacts.length >= 4, 'fact files are found through every encoding');
  // Only the unreadable and missing sources reach the synchronous reader, which reports them as before.
  assert.deepEqual(preRead.reads.sort(), ['folder.ts', 'missing.ts']);
});
