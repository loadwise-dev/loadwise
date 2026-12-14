import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import { tempDirectory } from '../../shared/temp-project.js';
import ts from 'typescript';
import { checkTypeSafetyHygiene } from '../../../lib/maintainability/quality/type-safety-hygiene.js';
import { checkTsconfigStrictness } from '../../../lib/maintainability/quality/tsconfig-strict.js';
import type { TestContext } from 'node:test';

function lines(file: string, source: string, ruleId: string): (number | undefined)[] {
  const sourceFile = ts.createSourceFile(file, source, ts.ScriptTarget.Latest, true);
  return checkTypeSafetyHygiene(sourceFile, file)
    .filter((finding) => finding.ruleId === ruleId)
    .map((finding) => finding.line);
}

test('focused-test-committed flags .only forms in test files', () => {
  const source = [
    "describe.only('a', () => {});",
    "it.only('b', () => {});",
    "test.only('c', () => {});",
    "suite.only('d', () => {});",
    "test.describe.only('e', () => {});",
    "describe.only.each([1])('f', () => {});",
    "fit('g', () => {});",
    "fdescribe('h', () => {});",
  ].join('\n');
  assert.deepEqual(lines('src/a.test.ts', source, 'focused-test-committed'), [1, 2, 3, 4, 5, 6, 7, 8]);
});

test('focused-test-committed leaves other code alone', () => {
  assert.deepEqual(lines('src/a.test.ts', "it('b', () => {});\nit.skip('c', () => {});", 'focused-test-committed'), []);
  assert.deepEqual(
    lines('src/a.test.ts', "const text = 'it.only(x)';\n// describe.only('x')", 'focused-test-committed'),
    [],
  );
  assert.deepEqual(lines('src/a.test.ts', 'fit(model, data);\nconst only = it.only;', 'focused-test-committed'), []);
  assert.deepEqual(lines('src/a.test.ts', 'cache.only(1);\nstore.test.only(2);', 'focused-test-committed'), []);
});

test('focused-test-committed leaves mock and helper exports alone', () => {
  const source = 'export const test = { only: (value: string) => value }; test.only("sample");';
  for (const file of ['src/__mocks__/fake-runner.ts', 'test-utils/fake-runner.ts']) {
    assert.deepEqual(lines(file, source, 'focused-test-committed'), []);
  }
});

test('focused-test-committed checks explicitly named cases in helper and story folders', () => {
  const source = "it.only('case', () => {});";
  for (const file of ['sandbox/worker.spec.ts', 'test-utils/worker.test.ts', 'stories/worker.cy.ts']) {
    assert.deepEqual(lines(file, source, 'focused-test-committed'), [1], file);
  }
});

test('focused-test-committed ignores files that are not tests', () => {
  assert.deepEqual(lines('src/runner.ts', "it.only('b', () => {});", 'focused-test-committed'), []);
  assert.deepEqual(lines('test/fixtures/a.test.ts', "it.only('b', () => {});", 'focused-test-committed'), []);
  assert.deepEqual(lines('test/unit/a.ts', "it.only('b', () => {});", 'focused-test-committed'), [1]);
});

test('ts-suppression-without-reason flags bare directives', () => {
  const source = [
    '// @ts-ignore',
    'a();',
    '// @ts-expect-error',
    'b();',
    '/* @ts-ignore */',
    'c();',
    '// @ts-nocheck',
    '// @ts-ignore -',
    'd();',
  ].join('\n');
  assert.deepEqual(lines('src/a.ts', source, 'ts-suppression-without-reason'), [1, 3, 5, 7, 8]);
});

test('ts-suppression-without-reason accepts a reason and ignores look-alikes', () => {
  const source = [
    '// @ts-ignore legacy typings omit this',
    'a();',
    '// @ts-expect-error: the library types are wrong',
    'b();',
    '/* @ts-ignore see issue 12 */',
    'c();',
    '// @ts-nocheck - generated glue',
    "const text = '// @ts-ignore';",
    '// the @ts-ignore flag is described here',
    '// @ts-check',
  ].join('\n');
  assert.deepEqual(lines('src/a.ts', source, 'ts-suppression-without-reason'), []);
});

test('ts-suppression-without-reason ignores inactive nested line comments', () => {
  const source = ['// if (dead) {', '//   // @ts-ignore', '// }', '/// @ts-expect-error', 'broken();'].join('\n');
  assert.deepEqual(lines('src/handler.ts', source, 'ts-suppression-without-reason'), [4]);
});

test('ts-suppression-without-reason requires a contiguous block comment prefix', () => {
  const source = [
    '/* // @ts-ignore */',
    'broken();',
    '/*',
    ' * // @ts-expect-error */',
    'broken();',
    '/* @ts-ignore */',
    'broken();',
    '/*// @ts-ignore */',
    'broken();',
    '/*',
    ' * @ts-expect-error */',
    'broken();',
  ].join('\n');
  assert.deepEqual(lines('src/handler.ts', source, 'ts-suppression-without-reason'), [6, 8, 10]);
});

test('ts-suppression-without-reason accepts an adjacent invalid-case explanation in tests', () => {
  const source = [
    '// invalid: non-json field as first argument',
    '// @ts-expect-error',
    "assertType<CollectionFields>(['json(id, color)']);",
    '// eslint-disable-next-line @typescript-eslint/ban-ts-comment',
    '// @ts-expect-error',
    'broken();',
    '// invalid: no reason attached to this directive because of the empty line',
    '',
    '// @ts-expect-error',
    'broken();',
  ].join('\n');
  const rule = 'ts-suppression-without-reason';
  assert.deepEqual(lines('sdk/tests/fields.test-d.ts', source, rule), [5, 9]);
  assert.deepEqual(lines('src/fields.ts', source, rule), [2, 5, 9]);
});

test('ts-suppression-without-reason skips declaration files and fixtures', () => {
  assert.deepEqual(lines('types/a.d.ts', '// @ts-ignore\nexport {};', 'ts-suppression-without-reason'), []);
  assert.deepEqual(lines('test/fixtures/a.ts', '// @ts-ignore\nexport {};', 'ts-suppression-without-reason'), []);
});

test('double-type-assertion flags casts through unknown and any', () => {
  const source = [
    'const a = value as unknown as User;',
    'const b = value as any as User;',
    'const c = (value as unknown) as User;',
    'const d = <User>(value as unknown);',
    'const e = <User><unknown>value;',
  ].join('\n');
  assert.deepEqual(lines('src/a.ts', source, 'double-type-assertion'), [1, 2, 3, 4, 5]);
});

test('double-type-assertion skips targets that use an enclosing type parameter', () => {
  const source = [
    'class Cleanup<Row extends object> {',
    '  clear() { return this.repo.update({ id }, { key: null } as unknown as QueryDeepPartialEntity<Row>); }',
    '}',
    'function pick<T>(value: unknown) { return value as unknown as T; }',
    'function wrap<T>(value: unknown) { return value as unknown as Array<T>; }',
    'function concrete<T>(value: unknown) { return value as unknown as Foo; }',
    'const outside = value as unknown as Array<string>;',
    'const plain = value as unknown as Foo;',
  ].join('\n');
  assert.deepEqual(lines('src/a.ts', source, 'double-type-assertion'), [6, 7, 8]);
});

test('double-type-assertion flags casts to a bare constrained type parameter', () => {
  const source = [
    'function Menu<T extends MenuItem>(props: Props<T>) {',
    '  return items.map((item) => props.renderMenuItem(item as unknown as T, index));',
    '}',
    'function loose<T extends unknown>(value: Foo) { return value as unknown as T; }',
    'function shadowed<T extends Item>() { return function inner<T>(value: Foo) { return value as unknown as T; }; }',
    'function partial<T extends Item>(value: Foo) { return value as unknown as Partial<T>; }',
    'function between<V extends Row, U extends Row>(payload: U) { return payload as unknown as V; }',
    'function indexed<V extends Row, K extends keyof V>(row: V, key: K) { return row[key] as unknown as V; }',
    'function local<T extends Item>(value: string) { return value as unknown as T; }',
    'function wrapped<T extends (unknown)>(value: Foo) { return value as unknown as T; }',
    'type Loose = unknown;',
    'function aliased<T extends Loose>(value: Foo) { return value as unknown as T; }',
    'function anyish<T extends (any)>(value: Foo) { return value as unknown as T; }',
    'function convert<U, T extends { id: string }>(value: U & { extra: boolean }) { return value as unknown as T; }',
    'function nested<U, T extends { id: string }>(value: (U & { a: 1 }) | string) { return value as unknown as T; }',
    'function shaped<T extends { id: string }>(value: { id: number } & { extra: boolean }) { return value as unknown as T; }',
  ].join('\n');
  assert.deepEqual(lines('src/a.ts', source, 'double-type-assertion'), [2, 9, 16]);
});

test('double-type-assertion leaves single and typed casts alone', () => {
  const source = [
    'const a = value as User;',
    'const b = value as unknown;',
    'const c = (value as Base) as User;',
    'const d = value as const;',
    "const e = 'x as unknown as T';",
  ].join('\n');
  assert.deepEqual(lines('src/a.ts', source, 'double-type-assertion'), []);
  assert.deepEqual(lines('src/a.js', 'const a = value;', 'double-type-assertion'), []);
  assert.deepEqual(lines('src/a.ts', 'const a = <User>value;\nconst b = <unknown>value;', 'double-type-assertion'), []);
});

function writeTsconfigs(context: TestContext, configs: Record<string, string>): string {
  const root = tempDirectory(context, 'tsconfig-strict-');
  for (const [file, text] of Object.entries(configs)) {
    fs.mkdirSync(path.dirname(path.join(root, file)), { recursive: true });
    fs.writeFileSync(path.join(root, file), text);
  }
  return root;
}

function tsconfigFindings(context: TestContext, configs: Record<string, string>): string[] {
  const root = writeTsconfigs(context, configs);
  return checkTsconfigStrictness(root, Object.keys(configs)).map((finding) => `${finding.file}:${finding.line}`);
}

test('tsconfig-strict-disabled flags strict false and bare strict opt-outs', (context) => {
  const found = tsconfigFindings(context, {
    'tsconfig.json': '{\n  // loose\n  "compilerOptions": {\n    "strict": false\n  }\n}',
    'packages/a/tsconfig.json': '{ "compilerOptions": { "noImplicitAny": false } }',
    'packages/b/tsconfig.build.json': '{ "compilerOptions": {\n "strictNullChecks": false } }',
  });
  assert.deepEqual(found, ['tsconfig.json:4', 'packages/a/tsconfig.json:1', 'packages/b/tsconfig.build.json:2']);
});

test('tsconfig-strict-disabled accepts strict projects and explicit strict', (context) => {
  const found = tsconfigFindings(context, {
    'tsconfig.json': '{ "compilerOptions": { "strict": true } }',
    'a/tsconfig.json': '{ "extends": "../tsconfig.json" }',
    'b/tsconfig.json': '{ "compilerOptions": { "target": "es2022", "strictPropertyInitialization": false } }',
    'd/tsconfig.json': 'not json at all {',
  });
  assert.deepEqual(found, []);
});

test('tsconfig-strict-disabled skips test, fixture and template configs', (context) => {
  const loose = '{ "compilerOptions": { "strict": false } }';
  const found = tsconfigFindings(context, {
    'tsconfig.test.json': loose,
    'tsconfig.spec.json': loose,
    'test/tsconfig.json': loose,
    'spec/tsconfig.json': loose,
    'specs/tsconfig.json': loose,
    '__tests__/tsconfig.json': loose,
    'fixtures/app/tsconfig.json': loose,
    'templates/app/tsconfig.json': loose,
    'examples/app/tsconfig.json': loose,
    'jsconfig.json': loose,
  });
  assert.deepEqual(found, []);
});

test('double-type-assertion skips setup in a dedicated end-to-end test directory', () => {
  const source = 'const database = (globalThis as unknown as { testDb: Database }).testDb;';
  assert.deepEqual(lines('backend/src/setup/database.ts', source, 'double-type-assertion'), [1]);
  assert.deepEqual(lines('backend/e2e-testing/setup/database.ts', source, 'double-type-assertion'), [1]);
  assert.deepEqual(lines('backend/e2e-test/setup/database.ts', source, 'double-type-assertion'), []);
});

test('double-type-assertion skips tests and generated code', () => {
  const source = 'const a = value as unknown as User;';
  assert.deepEqual(lines('src/a.test.ts', source, 'double-type-assertion'), []);
  assert.deepEqual(lines('src/generated/graphql.ts', source, 'double-type-assertion'), []);
  assert.deepEqual(lines('src/client.generated.ts', source, 'double-type-assertion'), []);
});

test('tsconfig-strict-disabled flags a sub-option opt-out even when strict is true', (context) => {
  const found = tsconfigFindings(context, {
    'tsconfig.json': '{ "compilerOptions": { "strict": true, "noImplicitAny": false } }',
    'c/tsconfig.json': '{ "compilerOptions": { "strict": true, "strictNullChecks": false } }',
  });
  assert.deepEqual(found, ['tsconfig.json:1', 'c/tsconfig.json:1']);
});

test('focused-test-committed flags chained, computed and aliased focused forms', () => {
  const source = [
    "import { test as nodeTest } from 'node:test';",
    "nodeTest.only('a', () => {});",
    "it['only']('b', () => {});",
    "test.concurrent.only('c', () => {});",
    "it.each(cases).only('d', () => {});",
    "it.only.each`x`('e', () => {});",
  ].join('\n');
  assert.deepEqual(lines('src/a.test.ts', source, 'focused-test-committed'), [2, 3, 4, 5, 6]);
});

test('focused-test-committed ignores an uninvoked .only.each reference', () => {
  assert.deepEqual(lines('src/a.test.ts', 'const parameterize = it.only.each;', 'focused-test-committed'), []);
});

test('focused-test-committed recognizes more test file names and folders', () => {
  const source = "it.only('b', () => {});";
  for (const file of ['integration-tests/a.ts', 'cypress/component/a.ts', 'src/a.e2e-spec.ts', 'src/a.cy.ts']) {
    assert.deepEqual(lines(file, source, 'focused-test-committed'), [1], file);
  }
  assert.deepEqual(lines('integration-tests/a.ts', 'const a = value as unknown as User;', 'double-type-assertion'), []);
});

test('ts-suppression-without-reason flags a trailing directive on a code line', () => {
  assert.deepEqual(lines('src/a.ts', 'setup(); // @ts-ignore\nbroken();', 'ts-suppression-without-reason'), [1]);
  const nested = ['function run() {', '  setup(); // @ts-ignore', '} // @ts-expect-error', 'broken();'].join('\n');
  assert.deepEqual(lines('src/a.ts', nested, 'ts-suppression-without-reason'), [2, 3]);
});

test('double-type-assertion flags a comment between as and unknown', () => {
  const source = 'const user = value as /* compatibility */ unknown as User;';
  assert.deepEqual(lines('src/a.ts', source, 'double-type-assertion'), [1]);
});

test('focused-test-committed flags a computed .each after .only', () => {
  assert.deepEqual(lines('src/a.test.ts', "it.only['each']([1])('case', () => {});", 'focused-test-committed'), [1]);
  assert.deepEqual(lines('src/a.test.ts', "const parameterize = it.only['each'];", 'focused-test-committed'), []);
});

test('ts-suppression-without-reason reads the directive on a block comment last line', () => {
  const bare = '/*\n * @ts-ignore */\nbroken();';
  const withReason = '/*\n * @ts-ignore legacy typings */\nbroken();';
  const reasonAbove = '/*\n * Legacy typings.\n * @ts-ignore */\nbroken();';
  assert.deepEqual(lines('src/a.ts', bare, 'ts-suppression-without-reason'), [1]);
  assert.deepEqual(lines('src/a.ts', withReason, 'ts-suppression-without-reason'), []);
  assert.deepEqual(lines('src/a.ts', reasonAbove, 'ts-suppression-without-reason'), []);
});
