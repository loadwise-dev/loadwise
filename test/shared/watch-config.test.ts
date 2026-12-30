import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import { watchConfig } from '../../lib/shared/watch-config.js';
import { tempProject } from './temp-project.js';

test('a watched source folder follows the covering compiler config and its active policy', (context) => {
  const root = tempProject(context, {
    'tsconfig.json': '{"include":["pkg/src/**/*.ts"]}',
    'loadwise.config.jsonc': '{"extends":"./root-policy.json"}',
    'root-policy.json': '{}',
    'pkg/tsconfig.json': '{"extends":"./node_modules/base/compiler.json","exclude":["src"]}',
    'pkg/node_modules/base/compiler.json': '{}',
    'pkg/loadwise.config.json': '{"extends":"./package-policy.json"}',
    'pkg/package-policy.json': '{}',
    'pkg/src/page.ts': '',
    'pkg/src-other/other.ts': '',
  });
  const directory = path.join(root, 'pkg', 'src');
  const tracked = (explicit?: string) =>
    new Set(
      watchConfig(directory, explicit)
        .dependenciesForCheck()
        .map((file) => path.relative(root, file).replaceAll('\\', '/')),
    );
  const initial = tracked();
  assert.ok(initial.has('pkg/tsconfig.json'));
  assert.ok(initial.has('pkg/node_modules/base/compiler.json'));
  assert.ok(initial.has('tsconfig.json'));
  assert.ok(initial.has('loadwise.config.jsonc') && initial.has('root-policy.json'));
  assert.ok(!initial.has('pkg/package-policy.json'));
  fs.writeFileSync(path.join(root, 'pkg/tsconfig.json'), '{"include":["src/**/*.ts"]}');
  const nearer = tracked();
  assert.ok(nearer.has('pkg/loadwise.config.json') && nearer.has('pkg/package-policy.json'));
  assert.ok(!nearer.has('root-policy.json') && !nearer.has('tsconfig.json'));
  assert.ok(!nearer.has('pkg/node_modules/base/compiler.json'));
  const explicit = tracked(path.join(root, 'root-policy.json'));
  assert.ok(explicit.has('pkg/tsconfig.json') && !explicit.has('pkg/package-policy.json'));
  fs.writeFileSync(path.join(directory, 'package.json'), '{}');
  assert.deepEqual(tracked(), new Set());
});

test('a local compiler config follows external bases independently of the selected Loadwise settings', (context) => {
  const root = tempProject(context, {
    'app/tsconfig.json': '{"extends":"../base.json"}',
    'app/main.ts': '',
    'base.json': '{"extends":"./strict.json"}',
    'strict.json': '{}',
    'next.json': '{}',
    'policy.json': '{}',
  });
  const app = path.join(root, 'app');
  const watch = watchConfig(app, path.join(root, 'policy.json'));
  const bases = () =>
    watch
      .dependenciesForCheck()
      .map((file) => path.relative(root, file))
      .sort();
  assert.deepEqual(bases(), ['base.json', 'strict.json']);
  assert.deepEqual(watch.dependencies(), []);
  fs.writeFileSync(path.join(app, 'tsconfig.json'), '{"\\u0065xtends":"../next.json"}');
  assert.deepEqual(bases(), ['next.json']);
  fs.writeFileSync(path.join(app, 'tsconfig.json'), '{}');
  assert.deepEqual(bases(), []);
});

test('watch tracks both implicit settings paths and respects explicit settings', (context) => {
  const root = tempProject(context);
  const json = path.join(root, 'loadwise.config.json');
  const jsonc = path.join(root, 'loadwise.config.jsonc');
  const watch = watchConfig(root, undefined);
  assert.deepEqual(watch.files, [json, jsonc]);
  fs.writeFileSync(jsonc, '// fallback\n{}');
  watch.dependencies();
  assert.equal(watch.previousSettings?.filename, jsonc);
  fs.writeFileSync(json, '{}');
  watch.dependencies();
  assert.equal(watch.previousSettings?.filename, json);
  assert.deepEqual(watchConfig(root, jsonc).files, [jsonc]);
});

test('watch follows inherited rule packs and their repairs outside the watched tree', (context) => {
  const pack = JSON.stringify({
    version: 1,
    namespace: 'team',
    rules: [{ id: 'no-legacy', kind: 'forbid-static-import', module: 'legacy', message: 'Avoid legacy.' }],
  });
  const root = tempProject(context, {
    'project/loadwise.config.json': '{"extends":"../base.json"}',
    'base.json': '{"rulePacks":["first.loadwise-rules.json"]}',
    'first.loadwise-rules.json': pack,
  });
  const watch = watchConfig(path.join(root, 'project'), undefined);
  const base = path.join(root, 'base.json');
  const first = path.join(root, 'first.loadwise-rules.json');
  const second = path.join(root, 'second.loadwise-rules.json');
  assert.deepEqual(watch.dependencies(), [base, first]);
  const previousSettings = watch.previousSettings;
  fs.writeFileSync(base, '{"rulePacks":["second.loadwise-rules.json"]}');
  assert.deepEqual(new Set(watch.dependencies()), new Set([base, first, second]));
  fs.writeFileSync(second, '{');
  assert.deepEqual(new Set(watch.dependencies()), new Set([base, first, second]));
  assert.equal(watch.previousSettings, previousSettings);
  fs.writeFileSync(second, pack);
  assert.deepEqual(watch.dependencies(), [base, second]);
  assert.notEqual(watch.previousSettings, previousSettings);
});
