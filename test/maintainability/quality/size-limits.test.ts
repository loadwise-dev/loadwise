import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import { tempDirectory } from '../../shared/temp-project.js';
import ts from 'typescript';
import { checkSizeLimits } from '../../../lib/maintainability/quality/size-limits.js';
import { loadPolicy } from '../../../lib/maintainability/project.js';
import type { Finding } from '../../../lib/shared/types.js';
import type { SizeLimits } from '../../../lib/maintainability/types/policy.js';

function check(source: string, limits?: SizeLimits, file = 'src/example.ts') {
  return checkSizeLimits(ts.createSourceFile(file, source, ts.ScriptTarget.Latest, true), file, limits);
}

const ruleIds = (findings: Finding[]) => findings.map((finding: Finding) => finding.ruleId);
const limitsOf = (overrides: Partial<SizeLimits> = {}): SizeLimits => ({
  largeModuleLines: 600,
  largeClassMembers: 30,
  longParameterCount: 5,
  ...overrides,
});

test('large-module counts lines of code, not comments or blank lines', () => {
  const code = Array.from({ length: 10 }, (_, index) => `const value${index} = ${index};`);
  const padded = code.flatMap((line) => [line, '', '// a comment']).join('\n');
  const findings = check(padded, limitsOf({ largeModuleLines: 9 }));
  assert.deepEqual(ruleIds(findings), ['large-module']);
  assert.match(findings[0].message, /10 lines of code \(limit 9/);
  assert.deepEqual(ruleIds(check(code.slice(0, 9).join('\n'), limitsOf({ largeModuleLines: 9 }))), []);
});

test('large-module counts every line of a multi-line statement and template literal', () => {
  const source = 'const text = `a\nb\nc`;\nfunction f() {\n  return 1;\n}';
  assert.deepEqual(ruleIds(check(source, limitsOf({ largeModuleLines: 5 }))), ['large-module']);
});

test('large-class counts methods and accessors but not plain data properties', () => {
  const methods = Array.from({ length: 4 }, (_, index) => `method${index}() {}`).join('\n');
  const fields = Array.from({ length: 10 }, (_, index) => `field${index}: string;`).join('\n');
  const limits = limitsOf({ largeClassMembers: 3 });
  assert.deepEqual(ruleIds(check(`class Service {\n${methods}\n}`, limits)), ['large-class']);
  assert.deepEqual(ruleIds(check(`class Service {\n${fields}\nmethod() {}\n}`, limits)), []);
});

test('large-class counts wrapped function fields and leaves type assertions on data alone', () => {
  const limits = limitsOf({ largeClassMembers: 1 });
  const ids = (body: string) => ruleIds(check(`class Service { ${body} }`, limits));
  assert.deepEqual(ids('handle = (() => 1) satisfies () => number; run = (function () {}) as () => void;'), [
    'large-class',
  ]);
  assert.deepEqual(ids('start() {} data = (42 as unknown) as () => number;'), []);
});

test('large-class counts implementations once per overload group and accessor bodies separately', () => {
  const limits = limitsOf({ largeClassMembers: 1 });
  const ids = (body: string) => ruleIds(check(`abstract class Service { ${body} }`, limits));
  assert.deepEqual(ids('run(value: string): void; run(value: number): void; run(value: string | number) {}'), []);
  assert.deepEqual(ids('constructor(id: string); constructor(id: number); constructor(id: string | number) {}'), []);
  assert.deepEqual(ids('abstract read(): string; abstract write(): void; start() {}'), []);
  assert.deepEqual(ids('get id() { return 1; } set id(value: number) {}'), ['large-class']);
  assert.deepEqual(ids('start() {} stop() {}'), ['large-class']);
  assert.deepEqual(ids('constructor() {} start() {}'), ['large-class']);
});

test('long-parameter-list counts positional parameters and treats a destructured object as one', () => {
  assert.deepEqual(ruleIds(check('function send(a, b, c, d, e, f) {}')), ['long-parameter-list']);
  assert.deepEqual(ruleIds(check('const send = (a, b, c, d, e, f, g) => {};')), ['long-parameter-list']);
  assert.deepEqual(ruleIds(check('function send(a, b, c, d, e) {}')), []);
  assert.deepEqual(ruleIds(check('function send({ a, b, c, d, e, f, g }, extra) {}')), []);
  assert.deepEqual(ruleIds(check('declare function send(a, b, c, d, e, f): void;')), []);
});

test('long-parameter-list ignores injection constructors and framework-supplied parameters', () => {
  const injected = '@Injectable() class A { constructor(a: A1, b: B, c: C, d: D, e: E, f: F) {} }';
  const propertyParameters = 'class A { constructor(private a: A1, private b: B, c: C, d: D, e: E, f: F) {} }';
  const handler = 'class A { find(@Param() a, @Query() b, @Body() c, @Req() d, @Res() e, @Headers() f, g) {} }';
  for (const source of [injected, propertyParameters, handler]) assert.deepEqual(ruleIds(check(source)), [], source);
  assert.deepEqual(ruleIds(check('class A { constructor(a, b, c, d, e, f) {} }')), ['long-parameter-list']);
});

test('test files are not checked', () => {
  assert.deepEqual(check('function send(a, b, c, d, e, f) {}', undefined, 'src/example.spec.ts'), []);
});

test('thresholds are configurable and validated in a policy file', (context) => {
  const root = tempDirectory(context, 'maint-limits-');
  const configure = (text: string) => fs.writeFileSync(path.join(root, 'policy.json'), text);
  assert.deepEqual(loadPolicy().limits, limitsOf());
  configure('{"limits":{"longParameterCount":3}}');
  assert.equal(loadPolicy(path.join(root, 'policy.json')).limits.longParameterCount, 3);
  configure('{"limits":{"longParameterCount":0}}');
  assert.throws(() => loadPolicy(path.join(root, 'policy.json')), /positive integer/);
  configure('{"limits":{"unknown":3}}');
  assert.throws(() => loadPolicy(path.join(root, 'policy.json')), /Allowed keys/);
});
