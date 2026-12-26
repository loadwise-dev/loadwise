import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import ts from 'typescript';
import type { Finding } from '../../lib/shared/types.js';
import { tempProject } from './temp-project.js';

const cli = path.resolve(import.meta.dirname, '../../bin/loadwise.js');
const rule = 'angular-subscribe-without-cleanup';

test('reviewed Angular subscription edit retains values before unsubscribe and stops after teardown', (context) => {
  const directory = tempProject(context, {
    'package.json': '{"type":"module","private":true}',
    'node_modules/@angular/core/package.json':
      '{"name":"@angular/core","type":"module","exports":{".":"./index.js","./rxjs-interop":"./rxjs-interop.js"}}',
    'node_modules/@angular/core/index.js': 'export function Component() { return (target) => target; }',
    'node_modules/@angular/core/rxjs-interop.js': [
      'const cleanup = [];',
      'export function endLifecycle() { for (const stop of cleanup.splice(0)) stop(); }',
      'export function takeUntilDestroyed() {',
      '  return (source) => ({ subscribe(callback) {',
      '    const subscription = source.subscribe(callback);',
      '    cleanup.push(() => subscription.unsubscribe());',
      '    return subscription;',
      '  } });',
      '}',
    ].join('\n'),
    'tsconfig.json':
      '{"compilerOptions":{"module":"NodeNext","experimentalDecorators":true},"include":["demo.component.ts"]}',
    'node_modules/rxjs/package.json':
      '{"name":"rxjs","type":"module","types":"./index.d.ts","exports":{".":{"types":"./index.d.ts","default":"./index.js"}}}',
    'node_modules/rxjs/index.d.ts': [
      'export declare class Subject<Value> {',
      '  subscribe(callback: (value: Value) => void): { unsubscribe(): void };',
      '  pipe(operator: (source: Subject<Value>) => Subject<Value>): Subject<Value>;',
      '  next(value: Value): void;',
      '}',
    ].join('\n'),
    'node_modules/rxjs/index.js': [
      'export class Subject {',
      '  listeners = new Set();',
      '  pipe(operator) { return operator(this); }',
      '  subscribe(callback) {',
      '    this.listeners.add(callback);',
      '    return { unsubscribe: () => this.listeners.delete(callback) };',
      '  }',
      '  next(value) { for (const callback of this.listeners) callback(value); }',
      '}',
    ].join('\n'),
    'demo.component.ts': [
      "import { Component } from '@angular/core';",
      "import { endLifecycle, takeUntilDestroyed } from '@angular/core/rxjs-interop';",
      "import { Subject } from 'rxjs';",
      'const observed = [];',
      "@Component({ selector: 'test-listener' })",
      'class Demo {',
      '  events = new Subject<number>();',
      '  constructor() { this.events.subscribe((value) => observed.push(value)); }',
      '}',
      'const demo = new Demo();',
      'demo.events.next(2);',
      'endLifecycle();',
      'demo.events.next(3);',
      'console.log(JSON.stringify(observed));',
    ].join('\n'),
  });
  const filename = path.join(directory, 'demo.component.ts');
  const original = fs.readFileSync(filename, 'utf8');
  const run = (...args: string[]) =>
    spawnSync(process.execPath, args, { cwd: directory, encoding: 'utf8', windowsHide: true });
  const perf = (...args: string[]) => run(cli, 'perf', '-p', '.', ...args);
  const behavior = (source: string) => {
    const compiled = ts.transpileModule(source, {
      compilerOptions: { module: ts.ModuleKind.ESNext, target: ts.ScriptTarget.ES2022, experimentalDecorators: true },
      reportDiagnostics: true,
    });
    assert.deepEqual(compiled.diagnostics, []);
    const result = run('--input-type=module', '--eval', compiled.outputText);
    assert.equal(result.status, 0, result.stderr);
    return result.stdout.trim();
  };
  assert.equal(behavior(original), '[2,3]');
  const scan = perf('--json', '--include-contextual');
  assert.ok(scan.stdout, scan.stderr);
  const report: { findings: Finding[] } = JSON.parse(scan.stdout);
  const candidate = report.findings.find(({ ruleId }) => ruleId === rule);
  assert.ok(candidate?.id, scan.stdout);
  assert.equal(candidate.fix?.requiresReview, true);
  assert.match(candidate.fix?.changes[0].after ?? '', /pipe\(takeUntilDestroyed\(\)\)/);
  const bulkFix = perf('--fix', '--yes');
  assert.equal(bulkFix.status, 0, bulkFix.stderr);
  assert.equal(fs.readFileSync(filename, 'utf8'), original);
  const applied = perf('--fix', '--only', candidate.id, '--json');
  assert.equal(applied.status, 0, applied.stderr);
  assert.equal(behavior(fs.readFileSync(filename, 'utf8')), '[2]');
  const rescan: { findings: Finding[] } = JSON.parse(perf('--json', '--include-contextual').stdout);
  assert.ok(!rescan.findings.some(({ ruleId }) => ruleId === rule));
});
