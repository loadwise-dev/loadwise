import assert from 'node:assert/strict';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import test from 'node:test';
import { compilerDigest, compilerFiles, prepareCompilerModule, withPlainNodePools } from './compiler-module.mjs';

const moduleName = 'github.com/loadwise-dev/loadwise/engine/internal/tsgo';
const upstream = 'example.test/upstream';
const imports = 'import alias "' + upstream + '/internal/vfs"';
const notice = '// https://' + upstream + '/issues/1';

function fixture(context) {
  const root = fs.mkdtempSync(path.join(os.tmpdir(), 'loadwise-compiler-'));
  context.after(() => fs.rmSync(root, { recursive: true, force: true }));
  const source = path.join(root, 'source');
  const target = path.join(root, 'private');
  fs.mkdirSync(path.join(source, 'internal/vfs'), { recursive: true });
  fs.writeFileSync(path.join(source, 'go.mod'), 'module ' + upstream + '\n\ngo 1.26\n');
  for (const name of ['LICENSE', 'NOTICE.txt', 'go.sum']) fs.writeFileSync(path.join(source, name), name);
  fs.writeFileSync(path.join(source, 'internal/vfs/data.bin'), Buffer.from([0, 255, 1]));
  fs.writeFileSync(path.join(source, 'internal/main.go'), notice + '\n' + imports);
  const digest = () => compilerDigest(compilerFiles(source));
  return { source, target, digest };
}

test('the compiler is private and the checkout, upstream links, attribution and embedded files survive', (context) => {
  const { source, target, digest } = fixture(context);
  const expected = digest();
  assert.equal(prepareCompilerModule(source, target, expected, true), false);
  assert.equal(fs.existsSync(target), false);
  prepareCompilerModule(source, target, expected);
  assert.equal(prepareCompilerModule(source, target, expected, true), true);
  assert.equal(fs.readFileSync(path.join(target, 'go.mod'), 'utf8'), 'module ' + moduleName + '\n\ngo 1.26\n');
  assert.equal(fs.readFileSync(path.join(source, 'internal/main.go'), 'utf8'), notice + '\n' + imports);
  assert.equal(
    fs.readFileSync(path.join(target, 'main.go'), 'utf8'),
    notice + '\nimport alias "' + moduleName + '/vfs"',
  );
  for (const name of ['LICENSE', 'NOTICE.txt', 'go.sum'])
    assert.deepEqual(fs.readFileSync(path.join(target, name)), fs.readFileSync(path.join(source, name)));
  assert.deepEqual(fs.readFileSync(path.join(target, 'vfs/data.bin')), Buffer.from([0, 255, 1]));
});

test('checking detects drift without repairing it and an unpinned checkout cannot change the build', (context) => {
  const { source, target, digest } = fixture(context);
  const expected = digest();
  prepareCompilerModule(source, target, expected);
  const generated = path.join(target, 'main.go');
  fs.writeFileSync(generated, 'changed');
  assert.equal(prepareCompilerModule(source, target, expected, true), false);
  assert.equal(fs.readFileSync(generated, 'utf8'), 'changed');
  prepareCompilerModule(source, target, expected);
  assert.equal(prepareCompilerModule(source, target, expected, true), true);
  fs.writeFileSync(path.join(source, 'internal/main.go'), 'not pinned');
  assert.throws(() => prepareCompilerModule(source, target, expected), /SHA-256/);
  assert.equal(fs.readFileSync(generated, 'utf8'), notice + '\nimport alias "' + moduleName + '/vfs"');
});

test('an interrupted first build can resume without adopting an unknown directory', (context) => {
  const { source, target, digest } = fixture(context);
  const expected = digest();
  const write = fs.writeFileSync;
  const interrupted = context.mock.method(fs, 'writeFileSync', (filename, ...args) => {
    if (filename === path.join(target, 'main.go')) throw new Error('interrupted');
    return write(filename, ...args);
  });
  assert.throws(() => prepareCompilerModule(source, target, expected), /interrupted/);
  interrupted.mock.restore();
  assert.equal(prepareCompilerModule(source, target, expected, true), false);
  prepareCompilerModule(source, target, expected);
  assert.equal(prepareCompilerModule(source, target, expected, true), true);
  const unknown = path.join(target, 'unrelated');
  fs.mkdirSync(unknown);
  fs.writeFileSync(path.join(unknown, 'main.go'), 'local');
  assert.throws(() => prepareCompilerModule(source, unknown, expected), /Unrecognized/);
  assert.equal(fs.readFileSync(path.join(unknown, 'main.go'), 'utf8'), 'local');
});

test('pin updates retire only files from the previous generation', (context) => {
  const { source, target, digest } = fixture(context);
  prepareCompilerModule(source, target, digest());
  fs.unlinkSync(path.join(source, 'internal/vfs/data.bin'));
  assert.equal(prepareCompilerModule(source, target, digest(), true), false);
  const previous = path.join(target, 'vfs/data.bin');
  assert.equal(fs.existsSync(previous), true);
  prepareCompilerModule(source, target, digest());
  assert.equal(fs.existsSync(previous), false);
  const unknown = path.join(target, 'local.go');
  fs.writeFileSync(unknown, 'unmanaged');
  assert.throws(() => prepareCompilerModule(source, target, digest()), /Unexpected file/);
  assert.equal(fs.readFileSync(unknown, 'utf8'), 'unmanaged');
});

test('every generic node pool becomes one plain type with the same New method', () => {
  const upstreamFactory = [
    'type NodeFactory struct {',
    '\ttokenPool core.Arena[Token]',
    '\tidentifierPool core.Arena[Identifier]',
    '\tunusedTokenPool core.Arena[Token]',
    '}',
    '',
  ].join('\n');
  const rewritten = withPlainNodePools(upstreamFactory);
  assert.doesNotMatch(rewritten, /core\.Arena/);
  assert.match(rewritten, /tokenPool poolOfToken\n\tidentifierPool poolOfIdentifier\n\tunusedTokenPool poolOfToken\n/);
  assert.equal(rewritten.match(/^type poolOfToken struct/gm).length, 1);
  assert.match(rewritten, /func \(pool \*poolOfIdentifier\) New\(\) \*Identifier/);
});
