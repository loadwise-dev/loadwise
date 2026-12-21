import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import ts from 'typescript';
import { excludedBy } from '../../lib/performance/analysis/unscanned-javascript.js';
import { readConfigDirectory } from '../../lib/performance/probe-caches.js';
import { tempProject } from '../shared/temp-project.js';

test('the Go planner preserves TypeScript glob order, case, depth and exclusions with one realpath per ordinary tree', (context) => {
  const root = tempProject(context, {
    'src/Root.ts': '',
    'src/lib/Other.ts': '',
    'src/lib/deeper/Button.tsx': '',
    'src/lib/deeper/Side.vue': '',
    'src/generated/hidden.ts': '',
    'src/lib/ignored.js': '',
    'src/lib/Types.d.ts': '',
    'test/test.ts': '',
  });
  const extensions = ['.tsx', '.ts', '.vue'];
  const includes = ['src/**/*.tsx', 'src/**/*', 'test/**/*.ts'];
  const excludes = ['src/generated'];
  const realpath = ts.sys.realpath;
  assert.ok(realpath);
  const resolutions: string[] = [];
  ts.sys.realpath = (directory) => {
    resolutions.push(directory);
    return realpath(directory);
  };
  context.after(() => (ts.sys.realpath = realpath));
  for (const depth of [undefined, 1, 3]) {
    const expected = ts.sys.readDirectory(root, extensions, excludes, includes, depth);
    resolutions.length = 0;
    assert.deepEqual(readConfigDirectory(root, extensions, excludes, includes, depth), expected);
    assert.equal(resolutions.length, 1);
  }
  fs.writeFileSync(path.join(root, 'src/added.ts'), '');
  assert.deepEqual(readConfigDirectory(root, extensions), ts.sys.readDirectory(root, extensions));
});

test('directory aliases and nested links visit the same files once in TypeScript order', (context) => {
  const root = tempProject(context, {
    'src/lib/example.ts': '',
    'other/second.ts': '',
  });
  const linkType = process.platform === 'win32' ? 'junction' : 'dir';
  try {
    fs.symlinkSync(path.join(root, 'src'), path.join(root, 'alias'), linkType);
    fs.symlinkSync(path.join(root, 'src/lib'), path.join(root, 'other/lib'), linkType);
  } catch {
    context.skip('this machine does not allow creating directory links');
    return;
  }
  const expected = ts.sys.readDirectory(root, ['.ts'], [], ['**/*']);
  assert.equal(expected.length, 2);
  assert.deepEqual(readConfigDirectory(root, ['.ts'], [], ['**/*']), expected);
});

test('inherited include roots outside the config folder keep extension priority and exclusions', (context) => {
  const root = tempProject(context, {
    'app/tsconfig.json': '{"extends":"../base.json"}',
    'base.json': JSON.stringify({
      compilerOptions: { allowJs: true },
      include: ['app/src/**/*', 'shared/**/*.ts'],
      exclude: ['shared/ignored'],
    }),
    'app/src/index.ts': '',
    'app/src/index.js': '',
    'app/src/other.js': '',
    'shared/nested/common.ts': '',
    'shared/ignored/skip.ts': '',
  });
  function roots(readDirectory: ts.System['readDirectory']) {
    const parsed = ts.getParsedCommandLineOfConfigFile(
      path.join(root, 'app/tsconfig.json'),
      {},
      {
        ...ts.sys,
        readDirectory,
        onUnRecoverableConfigFileDiagnostic: (diagnostic) => assert.fail(String(diagnostic.messageText)),
      },
    );
    assert.ok(parsed);
    assert.deepEqual(parsed.errors, []);
    return parsed.fileNames;
  }
  const expected = roots(ts.sys.readDirectory);
  assert.equal(expected.length, 3);
  assert.deepEqual(roots(readConfigDirectory), expected);
});

test('Go left-out JavaScript uses the same inherited exclusions for same-stem siblings', (context) => {
  const before = process.env.LOADWISE_ENGINE;
  context.after(() => {
    if (before === undefined) delete process.env.LOADWISE_ENGINE;
    else process.env.LOADWISE_ENGINE = before;
  });
  const root = tempProject(context, {
    'app/tsconfig.json': '{"extends":"../base.json","include":["src/**/*.ts"]}',
    'base.json': '{"exclude":["app/generated/**/*"]}',
    'app/src/view.ts': '',
    'app/src/view.js': '',
    'app/src/action.mjs': '',
    'app/generated/ignore.js': '',
  });
  const config = path.join(root, 'app/tsconfig.json');
  const files = ['app/src/view.js', 'app/src/action.mjs', 'app/generated/ignore.js'].map((file) =>
    path.join(root, file),
  );
  process.env.LOADWISE_ENGINE = 'js';
  const expected = files.map(excludedBy(config));
  assert.deepEqual(expected, [false, false, true]);
  process.env.LOADWISE_ENGINE = 'go';
  assert.deepEqual(files.map(excludedBy(config)), expected);
});

test('relative roots and systems without realpath use the standard directory reader', (context) => {
  const root = tempProject(context, { 'src/index.ts': '' });
  const realpath = ts.sys.realpath;
  context.after(() => (ts.sys.realpath = realpath));
  const read = context.mock.method(ts.sys, 'readDirectory');
  const relative = path.relative(process.cwd(), root);
  if (!path.isAbsolute(relative)) {
    assert.equal(readConfigDirectory(relative, ['.ts']).length, 1);
    assert.equal(read.mock.callCount(), 1);
  }
  ts.sys.realpath = undefined;
  const before = read.mock.callCount();
  assert.equal(readConfigDirectory(root, ['.ts']).length, 1);
  assert.equal(read.mock.callCount(), before + 1);
});
