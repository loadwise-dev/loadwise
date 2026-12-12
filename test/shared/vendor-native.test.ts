import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import { packagePath } from '../../lib/shared/package-root.js';
import { runNpm } from '../../scripts/pack-smoke.js';
import { tempProject } from './temp-project.js';

test('npm ships only live bindings and their documentation after an interrupted refresh', (context) => {
  const vendor = 'lib/performance/vendor';
  const { name, version, files: inventory } = JSON.parse(fs.readFileSync(packagePath('package.json'), 'utf8'));
  const root = tempProject(context, {
    'package.json': JSON.stringify({ name, version, files: inventory }),
    [`${vendor}/README.md`]: 'bindings',
    [`${vendor}/typescript/sync.js`]: 'live',
    [`${vendor}/typescript-stage-abc123/sync.js`]: 'partial',
    [`${vendor}/typescript-stage-abc123-previous/sync.js`]: 'old',
  });
  const pack = runNpm(['pack', '--dry-run', '--json', '--ignore-scripts'], root);
  assert.equal(pack.status, 0, pack.stderr);
  const [{ files }]: { files: { path: string }[] }[] = JSON.parse(pack.stdout);
  const shipped = files.map((file) => file.path).filter((name) => name.startsWith(vendor + '/'));
  assert.deepEqual(shipped.sort(), [`${vendor}/README.md`, `${vendor}/typescript/sync.js`]);
});

function vendorFixture(context: test.TestContext, secondaryVersion: string) {
  const sourceVersion = '7.2.0-beta';
  const root = tempProject(context, {
    'package.json': JSON.stringify({
      type: 'module',
      optionalDependencies: {
        '@typescript/typescript-linux-x64': sourceVersion,
        '@typescript/typescript-win32-x64': secondaryVersion,
      },
    }),
    'upstream/package.json': JSON.stringify({
      name: 'typescript',
      version: sourceVersion,
      exports: {
        './sync': './sync.js',
        './ast': './ast.js',
        './ast/is': './ast/is.js',
        './ast/utils': './ast/utils.js',
        './fs': './fs.js',
      },
    }),
    'upstream/LICENSE': 'license',
    'upstream/NOTICE.txt': 'notice',
    'upstream/vendor/vscode-jsonrpc/License.txt': 'license',
    'upstream/sync.js': 'export const sync = true;',
    'upstream/ast.js': '',
    'upstream/ast/is.js': '',
    'upstream/ast/utils.js': '',
    'upstream/fs.js': '',
    'lib/performance/vendor/typescript/preserve.txt': 'existing vendor file',
    'dist/scripts/vendor-native.js': fs.readFileSync(packagePath('dist/scripts/vendor-native.js'), 'utf8'),
    'dist/lib/shared/system/path-inside.js': fs.readFileSync(
      packagePath('dist/lib/shared/system/path-inside.js'),
      'utf8',
    ),
    'dist/lib/shared/package-root.js': fs.readFileSync(packagePath('dist/lib/shared/package-root.js'), 'utf8'),
  });
  // Resolve the real compiler without needing permission to create junctions on Windows.
  const module = path.join(root, 'node_modules/typescript');
  fs.mkdirSync(module, { recursive: true });
  fs.writeFileSync(path.join(module, 'package.json'), JSON.stringify({ type: 'module', exports: './index.js' }));
  fs.writeFileSync(
    path.join(module, 'index.js'),
    'export { default } from ' + JSON.stringify(import.meta.resolve('typescript')),
  );
  return {
    root,
    destination: path.join(root, 'lib/performance/vendor/typescript'),
    run: (extra: string[] = []) =>
      spawnSync(
        process.execPath,
        [...extra, path.join(root, 'dist/scripts/vendor-native.js'), path.join(root, 'upstream')],
        {
          encoding: 'utf8',
        },
      ),
  };
}

test('vendoring derives the expected source version from consistent native package pins', (context) => {
  const fixture = vendorFixture(context, '7.2.0-beta');
  const run = fixture.run();
  assert.equal(run.status, 0, run.stderr);
  assert.equal(fs.readFileSync(path.join(fixture.destination, 'sync.js'), 'utf8'), 'export const sync = true;');
});

test('vendoring rejects mismatched platform pins before changing the existing vendor directory', (context) => {
  const fixture = vendorFixture(context, '7.3.0-beta');
  const run = fixture.run();
  assert.equal(run.status, 1);
  assert.match(run.stderr, /native compiler platform pins disagree/i);
  assert.match(run.stderr, /typescript-linux-x64@7\.2\.0-beta/);
  assert.match(run.stderr, /typescript-win32-x64@7\.3\.0-beta/);
  assert.equal(fs.readFileSync(path.join(fixture.destination, 'preserve.txt'), 'utf8'), 'existing vendor file');
});

test('vendoring identifies the preserved backup when swap and restoration both fail', (context) => {
  const fixture = vendorFixture(context, '7.2.0-beta');
  const prelude = `import io from 'node:fs';
    const rename = io.renameSync;
    io.renameSync = (from, to) => {
      if (to === ${JSON.stringify(fixture.destination)}) throw new Error('injected failure');
      return rename(from, to);
    };`;
  const run = fixture.run(['--import', 'data:text/javascript,' + encodeURIComponent(prelude)]);
  assert.equal(run.status, 1);
  const parent = path.dirname(fixture.destination);
  const backups = fs.readdirSync(parent).filter((name) => name.endsWith('-previous'));
  assert.equal(backups.length, 1);
  const backup = path.join(parent, backups[0]);
  assert.ok(run.stderr.includes(backup));
  assert.equal(fs.readFileSync(path.join(backup, 'preserve.txt'), 'utf8'), 'existing vendor file');
});

for (const failure of ['missing import', 'interrupted copy', 'failed swap', 'outside export']) {
  test('vendoring preserves existing bindings after ' + failure, (context) => {
    const fixture = vendorFixture(context, '7.2.0-beta');
    const source = path.join(fixture.root, 'upstream');
    if (failure === 'missing import') fs.writeFileSync(path.join(source, 'sync.js'), "import './missing.js';");
    if (failure === 'outside export') {
      const manifest = path.join(source, 'package.json');
      fs.writeFileSync(manifest, fs.readFileSync(manifest, 'utf8').replace('./sync.js', '../package.json'));
    }
    const extra: string[] = [];
    if (failure === 'interrupted copy' || failure === 'failed swap') {
      const operation = failure === 'interrupted copy' ? 'copyFileSync' : 'renameSync';
      const prelude = `import io from 'node:fs';
        const original=io.${operation};
        let count = 0;
        io.${operation} = (...args) => {
          if (++count === 2) throw new Error('injected failure');
          return original(...args);
        };`;
      extra.push('--import', 'data:text/javascript,' + encodeURIComponent(prelude));
    }
    const run = fixture.run(extra);
    assert.equal(run.status, 1);
    assert.match(run.stderr, /missing.js|injected failure|External compiler file/);
    assert.equal(fs.readFileSync(path.join(fixture.destination, 'preserve.txt'), 'utf8'), 'existing vendor file');
    assert.deepEqual(fs.readdirSync(path.dirname(fixture.destination)), ['typescript']);
  });
}
