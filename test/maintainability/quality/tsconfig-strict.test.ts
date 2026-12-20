import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import { tempDirectory } from '../../shared/temp-project.js';
import { checkTsconfigStrictness } from '../../../lib/maintainability/quality/tsconfig-strict.js';
import type { TestContext } from 'node:test';
import type { Finding } from '../../../lib/shared/types.js';

const TYPESCRIPT_5 = JSON.stringify({ devDependencies: { typescript: '^5.4.0' } });
const TYPESCRIPT_6 = JSON.stringify({ devDependencies: { typescript: '^6.0.0' } });

// Each fixture is its own repository, so the TypeScript lookup never climbs into the temp folder.
function scan(context: TestContext, files: Record<string, string>, scanRoot = ''): Finding[] {
  const root = tempDirectory(context, 'tsconfig-strict-family-');
  fs.mkdirSync(path.join(root, '.git'));
  for (const [file, text] of Object.entries(files)) {
    fs.mkdirSync(path.dirname(path.join(root, file)), { recursive: true });
    fs.writeFileSync(path.join(root, file), text);
  }
  const configs = Object.keys(files)
    .filter((file) => file.endsWith('.json') && !file.endsWith('package.json') && file.startsWith(scanRoot))
    .map((file) => path.posix.relative(scanRoot, file));
  return checkTsconfigStrictness(path.join(root, scanRoot), configs);
}

function findings(context: TestContext, files: Record<string, string>, scanRoot = ''): string[] {
  return scan(context, files, scanRoot).map((finding) => `${finding.file}:${finding.line}`);
}

test('the final duplicate key sets strictness and empty solution configs delegate opt-outs', (context) => {
  const found = findings(context, {
    'a/tsconfig.json': '{"compilerOptions":{"strict":false,"strict":true}}',
    'b/tsconfig.json': '{"compilerOptions":{"strict":true},\n"compilerOptions":{"strict":false}}',
    'c/tsconfig.json': '{"compilerOptions":{"strict":false},"files":[],"references":[{"path":"./app"}]}',
    'd/tsconfig.json':
      '{"compilerOptions":{"strict":true,"noImplicitThis":false},"files":[],"references":[{"path":"./app"}]}',
    'e/tsconfig.json': '{"compilerOptions":{"strict":true,\n"strict":false}}',
    'd/app/tsconfig.json': '{"extends":"../tsconfig.json","include":["src"]}',
  });
  assert.deepEqual(found.sort(), ['b/tsconfig.json:2', 'd/app/tsconfig.json:1', 'e/tsconfig.json:2']);
});

function messages(context: TestContext, files: Record<string, string>, scanRoot = ''): string[] {
  return scan(context, files, scanRoot).map((finding) => `${finding.file}: ${finding.message}`);
}

test('tsconfig-strict-disabled flags a strict-family flag turned back off under strict mode', (context) => {
  const found = findings(context, {
    'a/tsconfig.json': '{ "compilerOptions": {\n "strict": true,\n "strictFunctionTypes": false } }',
    'b/tsconfig.json': '{ "compilerOptions": { "strict": true, "strictBindCallApply": false } }',
    'c/tsconfig.json': '{ "compilerOptions": { "strict": true, "noImplicitThis": false } }',
    'd/tsconfig.json': '{ "compilerOptions": { "strict": true, "strictBuiltinIteratorReturn": false } }',
    'e/base.json': '{ "compilerOptions": { "strict": true } }',
    'e/tsconfig.json': '{ "extends": "./base",\n "compilerOptions": { "useUnknownInCatchVariables": false } }',
    'f/loose.json': '{ "compilerOptions": { "strict": false } }',
    'f/strict.json': '{ "compilerOptions": { "strict": true } }',
    'f/tsconfig.json':
      '{ "extends": ["./loose.json", "./strict.json"],\n "compilerOptions": { "noImplicitThis": false } }',
  });
  assert.deepEqual(found.sort(), [
    'a/tsconfig.json:3',
    'b/tsconfig.json:1',
    'c/tsconfig.json:1',
    'd/tsconfig.json:1',
    'e/tsconfig.json:2',
    'f/tsconfig.json:2',
  ]);
});

test('tsconfig-strict-disabled leaves decorator and emit-only strict flags and unseen bases alone', (context) => {
  const found = findings(context, {
    'a/tsconfig.json': '{ "compilerOptions": { "strict": true, "strictPropertyInitialization": false } }',
    'b/tsconfig.json': '{ "compilerOptions": { "strict": true, "alwaysStrict": false } }',
    // A package base may or may not set strict; the scan cannot see it.
    'c/tsconfig.json': '{ "extends": "@tsconfig/strictest", "compilerOptions": { "strictFunctionTypes": false } }',
    'd/strict.json': '{ "compilerOptions": { "strict": true } }',
    'd/loose.json': '{ "compilerOptions": { "strict": false } }',
    'd/tsconfig.json':
      '{ "extends": ["./strict.json", "./loose.json"], "compilerOptions": { "noImplicitThis": false } }',
  });
  // The later unscanned base disables strict itself. The child's noImplicitThis adds no second finding.
  assert.deepEqual(found, ['d/tsconfig.json:1']);
});

test('inherited primary strictness opt-outs are reported once in the selected scope', (context) => {
  const configs = {
    'tsconfig.base.json': '{"compilerOptions":{"strict":false}}',
    'app/tsconfig.json': '{\n "extends":"../tsconfig.base.json"}',
    'app/tsconfig.build.json': '{"extends":"./tsconfig.json"}',
    'app/tsconfig.strict.json': '{"extends":"../tsconfig.base.json","compilerOptions":{"strict":true}}',
    'app/nulls.json': '{"compilerOptions":{"strict":true,"strictNullChecks":false}}',
    'app/tsconfig.nulls.json': '{"extends":"./nulls.json"}',
    'app/any.json': '{"compilerOptions":{"noImplicitAny":false}}',
    'app/tsconfig.any.json': '{"extends":"./any.json"}',
    'app/tsconfig.restored.json': '{"extends":"./any.json","compilerOptions":{"strict":true,"noImplicitAny":true}}',
  };
  assert.deepEqual(findings(context, configs).sort(), [
    'app/tsconfig.any.json:1',
    'app/tsconfig.nulls.json:1',
    'tsconfig.base.json:1',
  ]);
  assert.deepEqual(findings(context, configs, 'app').sort(), [
    'tsconfig.any.json:1',
    'tsconfig.json:2',
    'tsconfig.nulls.json:1',
  ]);
});

test('an empty solution passes a reported strictness opt-out through to its production children', (context) => {
  const configs = {
    'tsconfig.base.json': '{"compilerOptions":{"strict":false,"strictNullChecks":true,"noImplicitAny":false}}',
    'app/tsconfig.json':
      '{"extends":"../tsconfig.base.json","files":[],"include":[],"compilerOptions":{"module":"preserve"}}',
    'app/tsconfig.lib.json': '{\n "extends":"./tsconfig.json","include":["src"]}',
    'app/tsconfig.shared.json': '{"extends":"./tsconfig.json","files":[]}',
    'app/tsconfig.build.json': '{"extends":"./tsconfig.shared.json","include":["build"]}',
    'app/tsconfig.local.json': '{"extends":"./tsconfig.json",\n "compilerOptions":{"strict":false}}',
  };
  assert.deepEqual(findings(context, configs).sort(), ['app/tsconfig.local.json:2', 'tsconfig.base.json:1']);
  assert.deepEqual(findings(context, configs, 'app').sort(), [
    'tsconfig.build.json:1',
    'tsconfig.lib.json:2',
    'tsconfig.local.json:2',
  ]);
});

test('solution opt-outs, changed effects, multiple parents and cycles keep their own warnings', (context) => {
  const configs = {
    'tsconfig.base.json': '{"compilerOptions":{"strict":false}}',
    'tsconfig.solution.json': '{"extends":"./tsconfig.base.json","files":[]}',
    'tsconfig.override.json': '{"extends":"./tsconfig.base.json","files":[],"compilerOptions":{"strict":false}}',
    'tsconfig.guarded.json': '{"extends":"./tsconfig.override.json"}',
    'tsconfig.changed.json': '{"extends":"./tsconfig.solution.json","compilerOptions":{"strictNullChecks":true}}',
    'tsconfig.multiple.json': '{"extends":["./tsconfig.solution.json","./tsconfig.override.json"]}',
    'tsconfig.cycle-a.json': '{"extends":"./tsconfig.cycle-b.json","files":[]}',
    'tsconfig.cycle-b.json': '{"extends":"./tsconfig.cycle-a.json","files":[],"compilerOptions":{"strict":false}}',
    'tsconfig.circular.json': '{"extends":"./tsconfig.cycle-a.json"}',
  };
  assert.deepEqual(findings(context, configs).sort(), [
    'tsconfig.base.json:1',
    'tsconfig.changed.json:1',
    'tsconfig.circular.json:1',
    'tsconfig.guarded.json:1',
    'tsconfig.multiple.json:1',
  ]);
});

test('tsconfig-strict-disabled flags a missing strict when the project uses TypeScript before 6.0', (context) => {
  const found = findings(context, {
    'package.json': TYPESCRIPT_5,
    'tsconfig.json': '{\n  "compilerOptions": {\n    "target": "es2022"\n  }\n}',
    'packages/a/tsconfig.json': '{ "include": ["src"] }',
    'packages/b/base.json': '{ "compilerOptions": { "target": "es2022" } }',
    'packages/b/tsconfig.json': '{ "extends": "./base.json",\n "compilerOptions": { "outDir": "dist" } }',
    // Without strict, a strict-family opt-out is part of the same missing setting.
    'packages/c/tsconfig.json': '{ "compilerOptions": { "strictFunctionTypes": false } }',
    'packages/d/package.json': JSON.stringify({ name: 'd' }),
    'packages/d/node_modules/typescript/package.json': JSON.stringify({ version: '5.9.2' }),
    'packages/d/tsconfig.json': '{ "compilerOptions": {} }',
  });
  assert.deepEqual(found.sort(), [
    'packages/a/tsconfig.json:1',
    'packages/b/tsconfig.json:2',
    'packages/c/tsconfig.json:1',
    'packages/d/tsconfig.json:1',
    'tsconfig.json:2',
  ]);
});

test('tsconfig-strict-disabled reports an extended config that selects its own files, not its children', (context) => {
  const found = findings(context, {
    'package.json': TYPESCRIPT_5,
    'tsconfig.json': '{ "include": ["src"],\n "compilerOptions": { "target": "es2022" } }',
    'tsconfig.build.json': '{ "extends": "./tsconfig.json", "compilerOptions": { "outDir": "dist" } }',
    'tsconfig.test.json': '{ "extends": "./tsconfig.json", "include": ["src", "test"] }',
  });
  assert.deepEqual(found, ['tsconfig.json:2']);
});

test('tsconfig-strict-disabled takes the TypeScript version from the repository root of a scanned package', (context) => {
  const found = findings(
    context,
    {
      'package.json': TYPESCRIPT_5,
      'packages/a/package.json': JSON.stringify({ name: 'a' }),
      'packages/a/tsconfig.json': '{ "compilerOptions": { "target": "es2022" } }',
    },
    'packages/a',
  );
  assert.deepEqual(found, ['tsconfig.json:1']);
});

test('tsconfig-strict-disabled stays quiet when a missing strict may already be on', (context) => {
  const found = findings(context, {
    'six/package.json': TYPESCRIPT_6,
    'six/tsconfig.json': '{ "compilerOptions": { "target": "es2022" } }',
    'unknown/tsconfig.json': '{ "compilerOptions": { "target": "es2022" } }',
    'range/package.json': JSON.stringify({ devDependencies: { typescript: '>=5' } }),
    'range/tsconfig.json': '{ "compilerOptions": { "target": "es2022" } }',
    'installed/package.json': TYPESCRIPT_5,
    'installed/node_modules/typescript/package.json': JSON.stringify({ version: '6.0.3' }),
    'installed/tsconfig.json': '{ "compilerOptions": { "target": "es2022" } }',
    // A hoisted TypeScript 6 compiles a package that only declares a TypeScript 5 peer range.
    'hoisted/node_modules/typescript/package.json': JSON.stringify({ version: '6.0.1' }),
    'hoisted/packages/a/package.json': JSON.stringify({ peerDependencies: { typescript: '^5.0.0' } }),
    'hoisted/packages/a/tsconfig.json': '{ "compilerOptions": { "target": "es2022" } }',
  });
  assert.deepEqual(found, []);
});

test('tsconfig-strict-disabled skips bases, solution configs and explicit per-flag setups without strict', (context) => {
  const found = findings(context, {
    'package.json': TYPESCRIPT_5,
    'tsconfig.base.json': '{ "compilerOptions": { "target": "es2022" } }',
    'app/tsconfig.json': '{ "extends": "../tsconfig.base.json", "compilerOptions": { "strict": true } }',
    'tsconfig.json': '{ "files": [], "references": [{ "path": "./app" }] }',
    'lib/tsconfig.json': '{ "extends": "@tsconfig/node20", "compilerOptions": { "outDir": "dist" } }',
    'flags/tsconfig.json': '{ "compilerOptions": { "strictNullChecks": true, "noImplicitAny": true } }',
    'tsconfig.spec.json': '{ "compilerOptions": { "types": ["jest"] } }',
    'test/tsconfig.json': '{ "compilerOptions": {} }',
  });
  assert.deepEqual(found, []);
});

test('tsconfig-strict-disabled explains only the checks that are actually off', (context) => {
  const found = messages(context, {
    'package.json': TYPESCRIPT_5,
    'loose/tsconfig.json': '{ "compilerOptions": { "strict": false } }',
    'base/base.json': '{ "compilerOptions": { "noImplicitAny": true } }',
    'base/tsconfig.json':
      '{ "extends": "./base.json", "compilerOptions": { "strict": false, "strictNullChecks": true } }',
    'nulls/tsconfig.json': '{ "compilerOptions": { "strict": true, "strictNullChecks": false } }',
    'missing/tsconfig.json': '{ "compilerOptions": { "noImplicitAny": true } }',
    'family/tsconfig.json': '{ "compilerOptions": { "strict": true, "strictBindCallApply": false } }',
  });
  const advice = 'or turn it on in steps by fixing the errors per flag.';
  assert.deepEqual(found.sort(), [
    'base/tsconfig.json: This tsconfig turns off strict type checking, so callbacks with incompatible parameter types pass the compiler; `bind`, `call` and `apply` accept arguments of the wrong type; a `this` with an implicit `any` type passes unchecked; catch clause variables are typed `any` instead of `unknown`; results of built-in iterators are typed `any` instead of `undefined`. Enable `"strict": true`, ' +
      advice,
    'family/tsconfig.json: This tsconfig enables strict mode but turns `strictBindCallApply` back off, so `bind`, `call` and `apply` accept arguments of the wrong type. Remove the override, or fix the errors it hides.',
    'loose/tsconfig.json: This tsconfig turns off strict type checking, so null and undefined values and implicit `any` types pass the compiler and fail at runtime. Enable `"strict": true`, ' +
      advice,
    'missing/tsconfig.json: This tsconfig never sets `strict`, and TypeScript before 6.0 leaves it off by default, so null and undefined values pass the compiler and fail at runtime. Add `"strict": true`, ' +
      advice,
    'nulls/tsconfig.json: This tsconfig turns off strict type checking, so null and undefined values pass the compiler and fail at runtime. Set `"strictNullChecks": true` in `compilerOptions`.',
  ]);
});

test('tsconfig-strict-disabled recommends overriding inherited flags that strict alone cannot enable', (context) => {
  const [finding] = scan(context, {
    '_tsconfig.base.json': '{"compilerOptions":{"strict":false,"noImplicitAny":false,"strictNullChecks":true}}',
    'app/tsconfig.json': '{\n  "extends":"../_tsconfig.base.json"}',
  });
  assert.equal(finding.file, 'app/tsconfig.json');
  assert.equal(finding.line, 2);
  assert.equal(
    finding.message,
    'This tsconfig turns off strict type checking, so implicit `any` types pass the compiler unchecked. Set `"strict": true` and `"noImplicitAny": true` in `compilerOptions`.',
  );
});

test('tsconfig-strict-disabled reports a strict-family opt-out inherited from a base it does not scan', (context) => {
  const found = messages(context, {
    'a/base.json': '{ "compilerOptions": { "strict": true, "noImplicitThis": false } }',
    'a/tsconfig.json': '{ "extends": "./base.json", "include": ["src"] }',
    // Strict from one base and the opt-out from another add up to the same effective setting.
    'b/strict.json': '{ "compilerOptions": { "strict": true } }',
    'b/loose-this.json': '{ "compilerOptions": { "noImplicitThis": false } }',
    'b/tsconfig.json': '{ "extends": ["./strict.json", "./loose-this.json"] }',
    // A scanned base with the opt-out reports it once; its child stays quiet.
    'c/tsconfig.base.json': '{ "compilerOptions": { "strict": true, "noImplicitThis": false } }',
    'c/tsconfig.json': '{ "extends": "./tsconfig.base.json", "include": ["src"] }',
    // A child turning the flag back on is not reported.
    'd/base.json': '{ "compilerOptions": { "strict": true, "noImplicitThis": false } }',
    'd/tsconfig.json': '{ "extends": "./base.json", "compilerOptions": { "noImplicitThis": true } }',
  });
  const inherited =
    'This tsconfig enables strict mode but inherits `"noImplicitThis": false` through `extends`, so a `this` with an implicit `any` type passes unchecked. Set `"noImplicitThis": true`, or fix the errors it hides.';
  assert.deepEqual(found.sort(), [
    `a/tsconfig.json: ${inherited}`,
    `b/tsconfig.json: ${inherited}`,
    'c/tsconfig.base.json: This tsconfig enables strict mode but turns `noImplicitThis` back off, so a `this` with an implicit `any` type passes unchecked. Remove the override, or fix the errors it hides.',
  ]);
});

test('tsconfig-strict-disabled follows a relative extends out of a scanned workspace package', (context) => {
  const found = findings(
    context,
    {
      'package.json': TYPESCRIPT_5,
      'tsconfig.base.json': '{ "compilerOptions": { "strict": true } }',
      'packages/a/tsconfig.json':
        '{ "extends": "../../tsconfig.base.json",\n "compilerOptions": { "strictFunctionTypes": false } }',
      'packages/b/tsconfig.json': '{ "extends": "../../tsconfig.base.json", "compilerOptions": {} }',
    },
    'packages',
  );
  assert.deepEqual(found, ['a/tsconfig.json:2']);
});

test('tsconfig-strict-disabled reports a missing strict on configs that still compile files', (context) => {
  const found = findings(context, {
    'package.json': TYPESCRIPT_5,
    // An empty `files` beside a non-empty `include` still compiles the included files.
    'mixed/tsconfig.json': '{ "files": [], "include": ["src"], "compilerOptions": {} }',
    // tsc and editors compile the folder with a plain tsconfig.json; the build config inherits its gap.
    'nest/tsconfig.json': '{ "compilerOptions": { "target": "es2022" } }',
    'nest/tsconfig.build.json': '{ "extends": "./tsconfig.json", "exclude": ["test"] }',
    // A base that only a test config extends has no other config to report the gap.
    'tested/tsconfig.base.json': '{ "compilerOptions": { "target": "es2022" } }',
    'tested/tsconfig.spec.json': '{ "extends": "./tsconfig.base.json", "include": ["src"] }',
  });
  assert.deepEqual(found.sort(), ['mixed/tsconfig.json:1', 'nest/tsconfig.json:1', 'tested/tsconfig.base.json:1']);
});

test('tsconfig-strict-disabled skips example-apps sample configs while keeping production apps flagged', (context) => {
  const found = findings(context, {
    'package.json': TYPESCRIPT_5,
    'example-apps/credential-sync/tsconfig.json': '{ "compilerOptions": { "strict": false } }',
    'sample-apps/demo/tsconfig.json': '{ "compilerOptions": { "strict": false } }',
    'apps/credential-sync/tsconfig.json': '{ "compilerOptions": { "strict": false } }',
  });
  assert.deepEqual(found, ['apps/credential-sync/tsconfig.json:1']);
});

test('an unresolved preset does not imply sibling opt-outs', (context) => {
  const [issue] = scan(context, {
    'tsconfig.json': '{"extends":"@acme/preset","compilerOptions":{"noImplicitAny":false}}',
  });
  assert.doesNotMatch(issue.message, /null or undefined|strictNullChecks|"strict": true/);
});

test('a strict opt-out remains visible when a package base is unresolved', (context) => {
  const [issue] = scan(context, {
    'tsconfig.json': '{"extends":"no-installed-base","compilerOptions":{"strict":false}}',
  });
  assert.match(issue.message, /disables strict mode/);
});
