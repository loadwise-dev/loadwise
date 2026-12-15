import assert from 'node:assert/strict';
import test from 'node:test';
import { analyzeFile } from '../../lib/reliability/analyze.js';
import { checkDiscardedWriteCounts } from '../../lib/reliability/short-write.js';
import { withProgram } from '../performance/helpers.js';
import type { CompilerOptions } from 'typescript';

function findingsFor(source: string, rule: string, options?: CompilerOptions) {
  return withProgram(source, {}, analyzeFile, options).filter(({ ruleId }) => ruleId === rule);
}

test('flags Node stream connections that open the same path for truncating writes', () => {
  const source = `
    import * as fs from 'node:fs';
    import { pipeline as transfer } from 'node:stream/promises';
    export async function convert(file: string, other: string, fd: number) {
      await transfer(fs.createReadStream(file), fs.createWriteStream(file));
      fs.createReadStream('report.csv').pipe(fs.createWriteStream('report.csv', { flags: 'w+' }));
      await transfer(fs.createReadStream(file, 'utf8'), fs.createWriteStream(file));
      await transfer(fs.createReadStream(file, { encoding: 'utf8' }), fs.createWriteStream(file));
      await transfer(fs.createReadStream(file), fs.createWriteStream(other));
      await transfer(fs.createReadStream(file), fs.createWriteStream(file, { flags: 'wx' }));
      await transfer(fs.createReadStream(file), fs.createWriteStream(file, { fd }));
      await transfer(fs.createReadStream(file, { fd }), fs.createWriteStream(file));
      await transfer(fs.createReadStream(file, { fs: customFs }), fs.createWriteStream(file));
      await transfer(fs.createReadStream(file, { encoding: 'utf8', start: 2 }), fs.createWriteStream(file));
      await transfer(fs.createReadStream(file, { encoding: 'utf8', ...customOptions }), fs.createWriteStream(file));
      await transfer(fs.createReadStream(file, getReadOptions()), fs.createWriteStream(file));
      await transfer(fs.createReadStream(file, { get encoding() { return 'utf8'; } }), fs.createWriteStream(file));
      await transfer(fs.createReadStream(file, 'unknown-encoding'), fs.createWriteStream(file));
      await transfer(fs.createReadStream(file), fs.createWriteStream(file, { fs: customFs }));
      await transfer(fs.createReadStream(file), fs.createWriteStream(file, { windowsHandle: 123n }));
      await transfer(fs.createReadStream(file), fs.createWriteStream(file, { get flags() { return 'w'; } }));
      await transfer(fs.createReadStream(file), fs.createWriteStream(file, { mode: getMode() }));
      await transfer(fs.createReadStream(file), fs.createWriteStream(file, { ...customOptions }));
      await transfer(fs.createReadStream(file), fs.createWriteStream(file, { flags: 'a' }));
      const custom = { createReadStream: fs.createReadStream };
      await transfer(custom.createReadStream(file), fs.createWriteStream(file));
    }
  `;
  const findings = findingsFor(source, 'same-file-stream-truncation');
  assert.deepEqual(
    findings.map(({ line }) => line),
    [5, 6, 7, 8],
  );
  assert.ok(findings.every(({ message, fix }) => /truncat/.test(message) && !fix));
});

test('same-file streams follow transforms and exclude the pipeline callback', () => {
  const source = [
    "import * as fs from 'node:fs';",
    "import { pipeline } from 'node:stream/promises';",
    "import { pipeline as transfer } from 'node:stream';",
    "import { createGzip } from 'node:zlib';",
    'export async function copy(file: string, other: string) {',
    '  fs.createReadStream(file).pipe(createGzip()).pipe(createGzip()).pipe(fs.createWriteStream(file));',
    '  await pipeline(fs.createReadStream(file), createGzip(), fs.createWriteStream(file));',
    '  transfer(fs.createReadStream(file), createGzip(), fs.createWriteStream(file), done);',
    '  transfer(fs.createReadStream(file), createGzip(), fs.createWriteStream(other), done);',
    '  fs.createReadStream(file).pipe(createGzip()).pipe(fs.createWriteStream(file, { flags: "a" }));',
    '  const reader = fs.createReadStream(file);',
    '  const writer = fs.createWriteStream(file);',
    '  await pipeline(reader, createGzip(), writer, { end: true });',
    '}',
  ].join('\n');
  assert.deepEqual(
    findingsFor(source, 'same-file-stream-truncation').map(({ line }) => line),
    [6, 7, 8, 13],
  );
});

test('same-file streams require a valid Node write position', () => {
  const source = [
    "import * as fs from 'node:fs';",
    "import { pipeline } from 'node:stream/promises';",
    'export async function copy(file: string) {',
    '  await pipeline(fs.createReadStream(file), fs.createWriteStream(file, { start: 1.5 }));',
    '  await pipeline(fs.createReadStream(file), fs.createWriteStream(file, { start: null }));',
    '  await pipeline(fs.createReadStream(file), fs.createWriteStream(file, { start: 9007199254740992 }));',
    '  await pipeline(fs.createReadStream(file), fs.createWriteStream(file, { start: 2 }));',
    '}',
  ].join('\n');
  assert.deepEqual(
    findingsFor(source, 'same-file-stream-truncation').map(({ line }) => line),
    [7],
  );
});

test('same-file streams require the same unchanged path parameter', () => {
  const source = [
    "import * as fs from 'node:fs';",
    'export function unchanged(file: string) {',
    '  function shadow(file: string) { file = "other.txt"; return file; }',
    '  fs.createReadStream(file).pipe(fs.createWriteStream(file));',
    '}',
    'export function changed(file: string) {',
    '  const reader = fs.createReadStream(file);',
    '  file = "different.txt";',
    '  fs.createReadStream(file).pipe(fs.createWriteStream(file));',
    '}',
    'export function assigned(file: string) {',
    '  ({ file } = { file: "different.txt" });',
    '  fs.createReadStream(file).pipe(fs.createWriteStream(file));',
    '}',
  ].join('\n');
  assert.deepEqual(
    findingsFor(source, 'same-file-stream-truncation').map(({ line }) => line),
    [4],
  );
});

test('discarded Node FileHandle writes require the unchanged Node open factory', () => {
  const source = [
    "import fsp, { open } from 'node:fs/promises';",
    'const alias = fsp;',
    'declare const replacement: typeof fsp.open;',
    'alias["open"] = replacement;',
    'export async function copy(file: string, blocks: Uint8Array[]) {',
    "  const replaced = await fsp.open(file, 'w');",
    "  const builtin = await open(file, 'w');",
    '  for (const block of blocks) await replaced.write(block);',
    '  for (const block of blocks) await builtin.write(block);',
    '}',
  ].join('\n');
  assert.deepEqual(
    findingsFor(source, 'discarded-file-write-count').map(({ line }) => line),
    [9],
  );

  const unmodified = source.replace('alias["open"] = replacement;', 'alias.open;');
  assert.deepEqual(
    findingsFor(unmodified, 'discarded-file-write-count').map(({ line }) => line),
    [8, 9],
  );
});

test('discarded Node low-level writes distinguish a replaced fs member from a captured builtin', () => {
  const source = [
    "import fs from 'node:fs';",
    "import { openSync, writeSync as write } from 'node:fs';",
    'const alias = fs;',
    'declare function replacement(fd: number, bytes: Uint8Array): number;',
    'alias["writeSync"] = replacement;',
    'export function copy(file: string, blocks: Uint8Array[]) {',
    "  const descriptor = openSync(file, 'w');",
    '  for (const block of blocks) fs.writeSync(descriptor, block);',
    '  for (const block of blocks) write(descriptor, block);',
    '}',
  ].join('\n');
  assert.deepEqual(
    findingsFor(source, 'discarded-file-write-count').map(({ line }) => line),
    [9],
  );

  const unmodified = source.replace('alias["writeSync"] = replacement;', 'alias.readFileSync;');
  assert.deepEqual(
    findingsFor(unmodified, 'discarded-file-write-count').map(({ line }) => line),
    [8, 9],
  );
});

test('discarded Node low-level byte counts report direct streamed buffer writes', () => {
  const source = `
    import { openSync, writeSync as write } from 'node:fs';
    import { open as openAsync } from 'node:fs/promises';
    export async function copy(file: string, blocks: Uint8Array[], strings: string[], custom: { write(value: Uint8Array): void }) {
      const descriptor = openSync(file, 'w');
      const handle = await openAsync(file, 'w');
      for (const block of blocks) {
        write(descriptor, block);
        await handle.write(block);
      }
      for (const block of blocks) {
        const transferred = write(descriptor, block);
        if (transferred < block.length) throw new Error('short write');
        write(descriptor, block, 0, block.length, 0);
        custom.write(block);
      }
      for (const value of strings) write(descriptor, value);
      for (const block of blocks) if (block.length) write(descriptor, block);
      await handle.close();
      return write(descriptor, blocks[0]);
    }
  `;
  assert.deepEqual(
    findingsFor(source, 'discarded-file-write-count').map(({ line }) => line),
    [8, 9],
  );
});

test('discarded write counts include byte ranges and indexed loops', () => {
  const source = [
    "import { openSync, writeSync } from 'node:fs';",
    "import { open } from 'node:fs/promises';",
    'export async function copy(file: string, blocks: Uint8Array[]) {',
    "  const descriptor = openSync(file, 'w');",
    "  const handle = await open(file, 'w');",
    '  for (const block of blocks) writeSync(descriptor, block, 0, block.length, null);',
    '  for (const block of blocks) await handle.write(block, 0, block.length);',
    '  for (let index = 0; index < blocks.length; index++) writeSync(descriptor, blocks[index]);',
    '  let index = 0;',
    '  while (index < blocks.length) {',
    '    const block = blocks[index++];',
    '    await handle.write(block);',
    '  }',
    '  for (const block of blocks) writeSync(descriptor, block, 0, 0);',
    '  for (const block of blocks) writeSync(descriptor, block, "not an offset");',
    '  while (index < blocks.length) { const count = writeSync(descriptor, blocks[index++]); }',
    '  let next: Uint8Array | undefined;',
    '  while ((next = blocks.shift()) !== undefined) writeSync(descriptor, next);',
    '  while (false) writeSync(descriptor, blocks[index++]);',
    '  for (const block of blocks) writeSync(descriptor, block, -1, block.length);',
    '}',
  ].join('\n');
  assert.deepEqual(
    findingsFor(source, 'discarded-file-write-count').map(({ line }) => line),
    [6, 7, 8, 12, 18],
  );
});

test('discarded writes reuse byte types and bound exploration of a wide hierarchy', () => {
  const baseCount = 256;
  const loopCount = 24;
  const bases = Array.from({ length: baseCount }, (_, index) => `Parent${index}`);
  const declarations = bases.map((name) => `interface ${name} { readonly ${name}: boolean; }`).join('\n');
  const loops = Array.from(
    { length: loopCount },
    () =>
      'for (const chunk of wide) writeSync(descriptor, chunk);\n' +
      'for (const chunk of bytes) writeSync(descriptor, chunk);\n' +
      'for (const chunk of unrelated) record(descriptor, chunk);',
  ).join('\n');
  const source = `
    import { openSync, writeSync } from 'node:fs';
    ${declarations}
    interface Wide extends ${bases.join(', ')} {}
    interface Unrelated extends Wide {}
    interface DirectBytes extends Uint8Array {}
    interface Bytes extends DirectBytes {}
    declare function record(descriptor: number, data: Unrelated): void;
    export function copy(file: string, wide: Wide[], bytes: Bytes[], unrelated: Unrelated[]) {
      const descriptor = openSync(file, 'w');
      ${loops}
    }
  `;
  withProgram(source, {}, (program, sourceFile) => {
    const checker = program.getTypeChecker();
    let baseLookups = 0;
    let baseEntries = 0;
    const countedChecker = new Proxy(checker, {
      get(target, key, receiver) {
        if (key === 'getBaseTypes') {
          return (type: Parameters<typeof checker.getBaseTypes>[0]) => {
            baseLookups++;
            return new Proxy(checker.getBaseTypes(type), {
              get(bases, entry, receiver) {
                if (typeof entry === 'string' && /^\d+$/.test(entry)) baseEntries++;
                return Reflect.get(bases, entry, receiver);
              },
            });
          };
        }
        return Reflect.get(target, key, receiver);
      },
    });
    const findings = checkDiscardedWriteCounts(sourceFile, 'fixture.ts', countedChecker, true);
    assert.equal(findings.length, loopCount);
    assert.equal(baseLookups, 3);
    assert.equal(baseEntries, 130);
  });
});

test('discarded Node low-level writes stay quiet when the loop cannot prove advancement', () => {
  const source = `
    import { openSync, writeSync } from 'node:fs';
    import { open } from 'node:fs/promises';
    export async function oneShot(file: string, blocks: Uint8Array[], stop: boolean) {
      const descriptor = openSync(file, 'w');
      const handle = await open(file, 'w');
      for (const block of blocks) { writeSync(descriptor, block); break; }
      for (const block of blocks) { await handle.write(block); return; }
      for (const block of blocks) { writeSync(descriptor, block); { break; } }
      for (const block of blocks) { writeSync(descriptor, block); if (stop) break; }
    }
  `;
  assert.deepEqual(findingsFor(source, 'discarded-file-write-count'), []);
});

test('discarded Node low-level writes distinguish calls that never return from ordinary loop work', () => {
  const source = `
    import { openSync, writeSync } from 'node:fs';
    declare function stop(): never;
    declare function stopAsync(): Promise<never>;
    declare function record(): void;
    declare const optionalStop: (() => never) | undefined;
    export async function copy(file: string, blocks: Uint8Array[]) {
      const descriptor = openSync(file, 'w');
      for (const block of blocks) { writeSync(descriptor, block); stop(); }
      for (const block of blocks) { writeSync(descriptor, block); const result = stop(); }
      for (const block of blocks) { writeSync(descriptor, block); await stopAsync(); }
      for (const block of blocks) { stop(); writeSync(descriptor, block); }
      for (const block of blocks) { writeSync(descriptor, block); record(); }
      for (const block of blocks) { writeSync(descriptor, block); stopAsync(); }
      for (const block of blocks) { writeSync(descriptor, block); optionalStop?.(); }
      for (const block of blocks) { writeSync(descriptor, block); stop?.(); }
    }
  `;
  assert.deepEqual(
    findingsFor(source, 'discarded-file-write-count').map(({ line }) => line),
    [13, 14, 15],
  );
  assert.deepEqual(
    findingsFor(source, 'discarded-file-write-count', { strictNullChecks: false }).map(({ line }) => line),
    [13, 14, 15, 16],
  );
});

test('discarded Node low-level writes require a local FileHandle with proven dispatch', () => {
  const source = `
    import { open } from 'node:fs/promises';
    type Custom = { write(data: Uint8Array): Promise<unknown> };
    declare function configure(handle: Custom): void;
    declare function replacement(data: Uint8Array): Promise<unknown>;
    export async function virtual(file: string, blocks: Uint8Array[], userHandle: Custom, name: string) {
      const replaced = await open(file, 'w');
      replaced.write = replacement;
      for (const block of blocks) await replaced.write(block);
      const computed = await open(file, 'w');
      computed[name] = replacement;
      for (const block of blocks) await computed.write(block);
      const escaped = await open(file, 'w');
      configure(escaped);
      for (const block of blocks) await escaped.write(block);
      const proxied = await open(file, 'w');
      const alias = { proxied };
      configure(alias.proxied);
      for (const block of blocks) await proxied.write(block);
      for (const block of blocks) await userHandle.write(block);
    }
  `;
  assert.deepEqual(findingsFor(source, 'discarded-file-write-count'), []);
});
