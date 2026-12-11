import { test } from 'node:test';
import assert from 'node:assert/strict';
import { findingsOf, defaultFindingsOf } from './exposure-helpers.js';
import { lintBothWays } from './helpers.js';

const ruleId = 'nest-validation-without-whitelist';
const withPipe = (expression: string) =>
  `import { ValidationPipe } from '@nestjs/common';\ndeclare const app: any; declare const options: object; declare const flag: boolean;\napp.useGlobalPipes(${expression});`;
const pipeStub = {
  'node_modules/@nestjs/common/index.d.ts': 'export declare class ValidationPipe { constructor(options?: object); }',
};

test('a pipe without whitelist, or with whitelist false, is reported by default', () => {
  const expressions = [
    'new ValidationPipe()',
    'new ValidationPipe({ transform: true })',
    'new ValidationPipe({ whitelist: false })',
    'new ValidationPipe({ forbidNonWhitelisted: true })',
  ];
  for (const expression of expressions) {
    assert.equal(defaultFindingsOf(ruleId, withPipe(expression), pipeStub).length, 1, expression);
  }
});

test('whitelist that strips unknown fields without rejecting them is contextual', () => {
  const expressions = [
    'new ValidationPipe({ whitelist: true })',
    'new ValidationPipe({ whitelist: true, forbidNonWhitelisted: false })',
  ];
  for (const expression of expressions) {
    const findings = findingsOf(ruleId, withPipe(expression), pipeStub);
    assert.equal(findings.length, 1, expression);
    assert.match(findings[0].contextualReason ?? '', /stripped but not rejected/, expression);
    assert.match(findings[0].message, /strips undeclared properties/);
  }
});

test('namespace pipe options use the effective key and leave mutable or accessor values unknown', () => {
  const source = [
    "import * as nest from '@nestjs/common';",
    'new nest.ValidationPipe({ get whitelist() { return true; } });',
    'new nest.ValidationPipe({ whitelist: true, get forbidNonWhitelisted() { return true; } });',
    'new nest.ValidationPipe({ whitelist: false, whitelist: true, forbidNonWhitelisted: true });',
    'new nest.ValidationPipe({ whitelist: true, forbidNonWhitelisted: false, forbidNonWhitelisted: true });',
    'const changed = { whitelist: false };',
    'changed.whitelist = true;',
    'new nest.ValidationPipe(changed);',
    'const singleUse = { whitelist: false };',
    'new nest.ValidationPipe(singleUse);',
    'new nest.ValidationPipe({ get whitelist() { return true; }, whitelist: false });',
  ].join('\n');
  const { typed, untyped } = lintBothWays(source, pipeStub);
  for (const findings of [typed, untyped]) {
    assert.deepEqual(
      findings.filter((finding) => finding.ruleId === ruleId).map(({ line }) => line),
      [10, 11],
    );
  }
});

test('a whitelisting pipe, non-literal options and other classes are clean', () => {
  const clean = [
    'new ValidationPipe({ whitelist: true, forbidNonWhitelisted: true })',
    'new ValidationPipe({ whitelist: true, forbidNonWhitelisted: flag })',
    'new ValidationPipe(options)',
    'new ValidationPipe({ ...options })',
    'new ValidationPipe({ whitelist: flag })',
  ];
  for (const expression of clean) assert.equal(findingsOf(ruleId, withPipe(expression)).length, 0, expression);
  const otherPipe = 'declare class ValidationPipe {}\nnew ValidationPipe();';
  assert.equal(findingsOf(ruleId, otherPipe).length, 0);
});

test('resolves the Nest ValidationPipe namespace without installed package types', () => {
  const source = [
    "import * as nest from '@nestjs/common';",
    "import * as other from './other.js';",
    'new nest.ValidationPipe();',
    "new nest['ValidationPipe']({ whitelist: false });",
    'new nest.ValidationPipe({ whitelist: true, forbidNonWhitelisted: true });',
    'new other.ValidationPipe();',
    'function local(nest: typeof other) { return new nest.ValidationPipe(); }',
  ].join('\n');
  const { typed, untyped } = lintBothWays(source, {
    ...pipeStub,
    'other.ts': 'export class ValidationPipe {}',
  });
  for (const findings of [typed, untyped]) {
    assert.deepEqual(
      findings
        .filter((finding) => finding.ruleId === ruleId)
        .map(({ line, contextualReason }) => [line, !!contextualReason]),
      [
        [3, false],
        [4, false],
      ],
    );
  }
});
