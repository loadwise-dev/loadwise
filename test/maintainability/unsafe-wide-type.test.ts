import assert from 'node:assert/strict';
import test from 'node:test';
import ts from 'typescript';
import { checkTypeSafetyHygiene } from '../../lib/maintainability/quality/type-safety-hygiene.js';

function findings(source: string, file = 'src/module.ts'): { line?: number; level: string }[] {
  const sourceFile = ts.createSourceFile(file, source, ts.ScriptTarget.Latest, true);
  return checkTypeSafetyHygiene(sourceFile, file)
    .filter((finding) => finding.ruleId === 'unsafe-wide-type')
    .map((finding) => ({ line: finding.line, level: finding.contextualReason ? 'contextual' : 'default' }));
}

test('unsafe-wide-type: typeof function mappings do not imply a call signature', () => {
  const source = [
    'export type Primitive<T> = T extends "string" ? string : T extends "function" ? Function : unknown;',
    'export type Callback<T> = T extends "handler" ? Function : never;',
    'export type Other<T> = T extends "function" ? string : Function;',
    'export type Mixed<T> = T extends "function" ? Function : Object;',
  ].join('\n');
  assert.deepEqual(findings(source), [
    { line: 1, level: 'contextual' },
    { line: 2, level: 'default' },
    { line: 3, level: 'default' },
    { line: 4, level: 'default' },
  ]);
});

test('unsafe-wide-type: reports the positive example at its source location', () => {
  const source = [
    'export function on(event: string, callback: Function): void {}',
    'export interface Options { meta: Object; extra: {} }',
    'let settings: {} = load();',
  ].join('\n');
  assert.deepEqual(findings(source), [
    { line: 1, level: 'default' },
    { line: 2, level: 'default' },
    { line: 2, level: 'default' },
    { line: 3, level: 'contextual' },
  ]);
});

test('unsafe-wide-type: leaves the matching control quiet', () => {
  const source = [
    'type Name = "a" | (string & {});',
    'function present<T extends {}>(value: T) { return value; }',
    'class Panel extends Component<{}, State> {}',
    'type Props<P = {}> = P;',
    'export type ButtonClientProps = {};',
    'export const useFilters = ({}: {}) => [];',
    'export function header(): { Authorization: string } | {} { return {}; }',
    'export type Keys<T> = T extends Entity<infer S> ? keyof S : {};',
    'const empty = {};',
    'const keys = Object.keys(empty);',
    'export function on(callback: (...args: unknown[]) => unknown, meta: object): void {}',
  ].join('\n');
  assert.deepEqual(findings(source), []);
});

test('unsafe-wide-type: decorator metadata targets typed Function are contextual', () => {
  const source = 'export function hasHook(target: Function) { return Reflect.getMetadata(HOOK, target); }';
  assert.deepEqual(findings(source), [{ line: 1, level: 'contextual' }]);
  const constructors = 'export interface Step { entityClass: Function; entityClasses: Function[] }';
  assert.deepEqual(findings(constructors), [
    { line: 1, level: 'contextual' },
    { line: 1, level: 'contextual' },
  ]);
});

test('unsafe-wide-type: a type parameter named Object or Function is not the global type', () => {
  const source = [
    'export function identity<Object>(value: Object): Object { return value; }',
    'export interface Box<Function> { run: Function }',
    'export type Wrap<Object> = { value: Object };',
    'export class Holder<Function> { method(callback: Function) {} }',
    'export function use<Function>(handler: Function) {}',
  ].join('\n');
  assert.deepEqual(findings(source), []);
  const unshadowed = [
    'export function identity<T>(value: T, meta: Object): T { return value; }',
    'export function other<Object>(value: Object) { return value; }',
    'export function on(callback: Function) {}',
  ].join('\n');
  assert.deepEqual(findings(unshadowed), [
    { line: 1, level: 'default' },
    { line: 3, level: 'default' },
  ]);
});

test('unsafe-wide-type: a locally declared Function type is not the global one', () => {
  assert.deepEqual(findings("import type { Function } from './model';\nexport const run: Function = load();"), []);
});

test('unsafe-wide-type: semicolon-free imports shadow only their local names', () => {
  const source = [
    "import { Callback } from './model'",
    'export const run: Function = load()',
    "import type { Record as Object } from './other'",
    'export const info: Object = read()',
  ].join('\n');
  assert.deepEqual(findings(source), [{ line: 2, level: 'default' }]);
  assert.deepEqual(findings(source.replace('Callback', 'type Function as Callback')), [{ line: 2, level: 'default' }]);
});
