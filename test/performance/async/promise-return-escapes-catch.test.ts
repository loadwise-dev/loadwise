import assert from 'node:assert/strict';
import test from 'node:test';
import { lint } from '../helpers.js';
import { scanWithFixes } from '../site-fix-helpers.js';
import type { Finding } from '../../../lib/shared/types.js';
import { fixOf } from '../../types/finding-fix.js';
import * as ts from 'typescript';

const ruleId = 'promise-return-escapes-catch';
const declarations = `declare function loadValue(): Promise<string>;
declare const pendingValue: PromiseLike<string>;
declare function recoverFailure(): string;
declare function releaseResource(): void;
`;

function reported(source: string) {
  return lint(declarations + source).filter((finding: Finding) => finding.ruleId === ruleId);
}

test('reviewed return await catches the rejection and withholds edits across cleanup boundaries', async (context) => {
  const source = `async function respond(load: () => Promise<string>) {
    try {
      return load();
    } catch {
      return "handled";
    }
  }`;
  const cleanup = `async function cleanup(load: () => Promise<string>, release: () => void) {
    try { return load(); } catch { return "handled"; } finally { release(); }
  }`;
  const findings = scanWithFixes(context, { 'src.ts': source + '\n' + cleanup }).findings.filter(
    (finding) => finding.ruleId === ruleId,
  );
  assert.equal(findings.length, 2);
  assert.equal(fixOf(findings[0]).requiresReview, true);
  assert.equal(findings[1].fix, undefined);
  const [change] = fixOf(findings[0]).changes;
  const fixed = source.replace(change.before, () => change.after);
  const load = (text: string) => new Function(ts.transpile(text) + '\nreturn respond;')();
  const failure = () => Promise.reject(new Error('unavailable'));
  await assert.rejects(load(source)(failure), /unavailable/);
  assert.equal(await load(fixed)(failure), 'handled');
  assert.equal(await load(fixed)(() => Promise.resolve('ok')), 'ok');
  assert.deepEqual(reported(fixed), []);
});

test('rest parameters give promise executors access to reject', () => {
  const source = `async function load() {
    try { return new Promise((...callbacks) => callbacks[1](new Error())); }
    catch { return recoverFailure(); }
  }`;
  assert.equal(reported(source).length, 1);
});

test('returns of standard promises and PromiseLike values can bypass a local catch', () => {
  const findings = reported(`async function load() {
  try {
    return loadValue();
  } catch {
    return recoverFailure();
  }
}
const loadWithCleanup = async () => {
  try {
    try {
      return (pendingValue);
    } finally {
      releaseResource();
    }
  } catch {
    return recoverFailure();
  }
};`);
  assert.deepEqual(
    findings.map(({ line }) => line),
    [7, 15],
  );
  assert.match(findings[0].message, /rejection.+bypass.+catch.*return await/i);
  assert.equal(findings[0].suggestion, undefined);
});

test('a fulfilled Promise.resolve stays quiet but one that adopts another promise is reported', () => {
  const findings = reported(`async function done() {
  try {
    await loadValue();
    return Promise.resolve();
  } catch (error) {
    return Promise.reject(error);
  }
}
async function label() {
  try {
    return Promise.resolve('ready');
  } catch {
    return recoverFailure();
  }
}
async function adopted() {
  try {
    return Promise.resolve(loadValue());
  } catch {
    return recoverFailure();
  }
}`);
  assert.deepEqual(
    findings.map(({ line }) => line),
    [22],
  );
});

test('Promise.resolve on a local Promise binding is not treated as already fulfilled', () => {
  const findings = reported(`async function shadowed() {
  const Promise = { resolve: (label: string) => globalThis.Promise.reject(new Error(label)) };
  try {
    return Promise.resolve('ready');
  } catch {
    return recoverFailure();
  }
}`);
  assert.deepEqual(
    findings.map(({ line }) => line),
    [8],
  );
});

test('Promise.resolve on an alias of the global Promise stays quiet', () => {
  const findings = reported(`const Promise = globalThis.Promise;
async function aliased() {
  try {
    return Promise.resolve('ready');
  } catch {
    return recoverFailure();
  }
}
async function adoptedThroughAlias() {
  try {
    return Promise.resolve(loadValue());
  } catch {
    return recoverFailure();
  }
}`);
  assert.deepEqual(
    findings.map(({ line }) => line),
    [15],
  );
});

test('awaited returns, nonstandard thenables, generators, and returns outside the guarded try stay quiet', () => {
  assert.deepEqual(
    reported(`declare const unrelated: { then(callback: () => void): void };
declare function unknownValue(): any;
async function awaited() {
  try { return (await loadValue()); } catch { return recoverFailure(); }
}
async function syncValue() {
  try { return unrelated; } catch { return recoverFailure(); }
}
async function untyped() {
  try { return unknownValue(); } catch { return recoverFailure(); }
}
async function cleanupOnly() {
  try { return loadValue(); } finally { releaseResource(); }
}
async function catchArm() {
  try { await loadValue(); } catch { return loadValue(); }
}
async function finallyArm() {
  try { await loadValue(); } catch { recoverFailure(); } finally { return loadValue(); }
}
async function nested() {
  try { const callback = async () => { return loadValue(); }; return callback; }
  catch { return recoverFailure(); }
}
async function* generator() {
  try { return loadValue(); } catch { return recoverFailure(); }
}
function synchronous() {
  try { return loadValue(); } catch { return recoverFailure(); }
}
async function noValue() {
  try { return; } catch { return recoverFailure(); }
}`),
    [],
  );
});

test('an immediate downstream retry or fallback retains the original rejection path', (context) => {
  const flow = (fallback: string, local = 'return "local fallback";') => `
    declare function primary(key: string): Promise<string>;
    declare function backup(): Promise<string>;
    let operation = primary;
    Promise.resolve().then((async () => {
      try { return operation("primary"); } catch (error) { ${local} }
    })).catch(${fallback});
  `;
  const { findings } = scanWithFixes(context, {
    'retry.ts': flow('() => operation("primary")'),
    'other-argument.ts': flow('() => operation("secondary")'),
    'backup.ts': flow('(async () => { return (await backup()); })'),
    'awaited.ts': flow('async () => { await backup(); }'),
    'reviewed.ts': flow('() => backup()').replace(
      'try { return operation("primary"); }',
      'try {\n// loadwise-reviewed promise-return-escapes-catch -- Keep existing recovery.\nreturn operation("primary"); }',
    ),
    'replaced.ts': flow('() => { operation = backup; return operation("primary"); }'),
    'outer.ts': flow('() => backup()').replace(
      'try { return operation("primary"); }',
      'try { try { return operation("primary"); } catch (error) { throw error; } }',
    ),
    'rethrow.ts': flow('() => backup()', 'console.warn(error); throw error;'),
    'throw-if.ts': flow('() => backup()', 'if (error) { throw error; } throw new Error();'),
    'throw-switch.ts': flow(
      '() => backup()',
      'switch (error) { case 0: case 1: throw error; default: throw new Error(); }',
    ),
    'recover-switch.ts': flow('() => backup()', 'switch (error) { case 1: throw error; }'),
    'separate.ts': flow('() => backup()').replace(')).catch(', ')); Promise.reject().catch('),
  });
  const matches = findings.filter((finding) => finding.ruleId === ruleId);
  assert.equal(matches.length, 12);
  const reviewed = matches.find((finding) => finding.file?.endsWith('reviewed.ts'));
  assert.match(reviewed?.contextualReason ?? '', /Reviewed in source: Keep existing recovery/);
  assert.equal(reviewed?.fix, undefined);
  for (const name of ['retry', 'other-argument', 'backup', 'awaited', 'replaced', 'outer', 'recover-switch']) {
    const finding = matches.find((entry) => entry.file?.endsWith(name + '.ts'));
    assert.match(finding?.contextualReason ?? '', /retry or fallback/, name);
    assert.equal(finding?.fix, undefined, name);
  }
  for (const name of ['rethrow', 'throw-if', 'throw-switch', 'separate']) {
    const finding = matches.find((entry) => entry.file?.endsWith(name + '.ts'));
    assert.equal(finding?.contextualReason, undefined, name);
    assert.equal(finding?.fix?.requiresReview, true, name);
  }
});
