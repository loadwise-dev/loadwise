import assert from 'node:assert/strict';
import test from 'node:test';
import { scanWithFixes, requireFix } from './site-fix-helpers.js';
import type { TestContext } from 'node:test';
import type { FindingFix, FixChange } from '../../lib/shared/types.js';

function findingsFor(context: TestContext, ruleId: string, source: string) {
  return scanWithFixes(context, { 'src.ts': source }).findings.filter((finding) => finding.ruleId === ruleId);
}

function applied(source: string, fix: FindingFix | undefined) {
  assert.ok(fix, 'expected the finding to carry a fix');
  return fix.changes.reduce(
    (text: string, change: FixChange) => text.replace(change.before, () => change.after),
    source,
  );
}

test('an unawaited async guard in an async function gets an await fix that needs review', (context) => {
  const source = `async function assertMutable(id: string): Promise<void> {
  if (!id) throw new Error('locked');
}
declare function save(id: string): Promise<void>;
export async function update(id: string) {
  assertMutable(id);
  await save(id);
}
`;
  const [finding] = findingsFor(context, 'floating-promise', source);
  assert.equal(requireFix(finding).requiresReview, true);
  assert.match(applied(source, finding.fix), /\n {2}await assertMutable\(id\);\n/);
  assert.deepEqual(findingsFor(context, 'floating-promise', applied(source, finding.fix)), []);
});

test('the await fix needs review inside a loop, for background-looking names and for contextual findings', (context) => {
  const source = `declare function save(id: string): Promise<void>;
declare function publish(topic: string): Promise<void>;
async function quietly(): Promise<void> {
  try {
    await save('a');
  } catch {
    return;
  }
}
export async function run(ids: string[]) {
  for (const id of ids) {
    save(id);
  }
  publish('updated');
  quietly();
}
`;
  const findings = findingsFor(context, 'floating-promise', source);
  assert.equal(findings.length, 3);
  for (const finding of findings) assert.equal(requireFix(finding).requiresReview, true);
  assert.match(requireFix(findings[0]).note ?? '', /Each iteration now waits/);
});

test('no await fix outside async functions or for nested statements', (context) => {
  const source = `declare function save(id: string): Promise<void>;
export function handle(req: object, res: object) {
  save('a');
}
export async function run(ids: string[], flag: boolean) {
  if (flag) save('b');
}
`;
  const findings = findingsFor(context, 'floating-promise', source);
  assert.equal(findings.length, 2);
  for (const finding of findings) assert.equal(finding.fix, undefined);
});

test('no await fix inside an async listener callback, whose promise the emitter drops', (context) => {
  const source = `declare function save(id: string): Promise<void>;
declare const transport: { on(event: string, listener: (message: string) => Promise<void>): void };
declare const target: { addEventListener(event: string, listener: () => Promise<void>): void };
transport.on('message', async (message) => {
  save(message);
});
process.once('beforeExit', async function () {
  save('exit');
});
target.addEventListener('click', async () => {
  save('click');
});
export async function run(ids: string[]) {
  transport.on('message', async () => {
    ids.forEach(async (id) => {
      await save(id);
    });
  });
  save('run');
}
`;
  const findings = findingsFor(context, 'floating-promise', source);
  assert.equal(findings.length, 5);
  const [onMessage, onceExit, onClick, forEach, plain] = findings;
  for (const finding of [onMessage, onceExit, onClick, forEach]) assert.equal(finding.fix, undefined);
  assert.match(applied(source, plain.fix), /\n {2}await save\('run'\);\n/);
});

test('no await fix inside wrapped listener callbacks or bracket listener methods', (context) => {
  const source = `declare function save(): Promise<void>;
declare const transport: { on(event: string, listener: () => Promise<void>): void };
transport.on('wrapped', (async () => { save(); }));
transport.on('asserted', (async () => { save(); }) as () => Promise<void>);
transport['on']('bracket', async () => { save(); });
`;
  const findings = findingsFor(context, 'floating-promise', source);
  assert.equal(findings.length, 3);
  for (const finding of findings) assert.equal(finding.fix, undefined);
});

test('an async forEach in an async function becomes a for...of loop, for review', (context) => {
  const source = `declare function save(id: string): Promise<void>;
export async function run(ids: string[]) {
  ids.forEach(async (id) => {
    await save(id);
  });
  ids.forEach(async (id) => await save(id));
}
`;
  const findings = findingsFor(context, 'floating-promise', source);
  assert.equal(findings.length, 2);
  for (const finding of findings) assert.equal(requireFix(finding).requiresReview, true);
  const fixed = findings.reduce((text, finding) => applied(text, finding.fix), source);
  assert.match(fixed, /for \(const id of ids\) \{\n {4}await save\(id\);\n {2}\}/);
  assert.match(fixed, /for \(const id of ids\) \{ await save\(id\); \}/);
  assert.deepEqual(findingsFor(context, 'floating-promise', fixed), []);
});

test('forEach rewrites skip optional calls, rest callbacks and Map values', (context) => {
  const source = `declare function save(id: string): Promise<void>;
export async function run(ids: string[], optional: string[] | undefined, lookup: Map<number, string>) {
  optional?.forEach(async (id) => await save(id));
  ids.forEach?.(async (id) => await save(id));
  ids.forEach(async (...args) => await save(args[0]));
  lookup.forEach(async (id) => await save(id));
}
`;
  const findings = findingsFor(context, 'floating-promise', source);
  assert.equal(findings.length, 3);
  for (const finding of findings) assert.equal(finding.fix, undefined);
});

test('no forEach rewrite when the callback returns, uses this or arguments, reassigns its item or the owner is sync', (context) => {
  const source = `declare function save(id: string): Promise<void>;
export async function run(ids: string[]) {
  ids.forEach(async (id) => {
    if (!id) return;
    await save(id);
  });
  ids.forEach(async function (id) {
    await save(arguments[0]);
  });
  ids.forEach(async (id) => {
    id = id.trim();
    await save(id);
  });
}
export function handle(req: object, res: object, ids: string[]) {
  ids.forEach(async (id) => {
    await save(id);
  });
}
`;
  const findings = findingsFor(context, 'floating-promise', source);
  assert.equal(findings.length, 4);
  for (const finding of findings) assert.equal(finding.fix, undefined);
});

test('a catch that reruns the escaped work is contextual and gets no return await fix', (context) => {
  const source = `declare function withCache<T>(load: () => Promise<T>): Promise<T>;
declare function loadDuringOutage(id: string): Promise<string>;
export async function cached<T>(load: () => Promise<T>) {
  try {
    return withCache(load);
  } catch {
    return await load();
  }
}
export async function state(id: string) {
  try {
    return loadDuringOutage(id);
  } catch {
    return loadDuringOutage(id);
  }
}
`;
  const findings = findingsFor(context, 'promise-return-escapes-catch', source);
  assert.equal(findings.length, 2);
  for (const finding of findings) {
    assert.match(finding.contextualReason ?? '', /run that work twice/);
    assert.equal(finding.fix, undefined);
  }
});

test('a return inside a try within a for...of loop gets a reviewed return await fix', (context) => {
  const source = `declare function request(url: string): Promise<{ ok: boolean; json(): Promise<string> }>;
export async function predict(urls: string[]) {
  for (const url of urls) {
    try {
      const response = await request(url);
      if (response.ok) {
        return response.json();
      }
    } catch {
      continue;
    }
  }
  throw new Error('no server');
}
`;
  const [finding] = findingsFor(context, 'promise-return-escapes-catch', source);
  assert.equal(requireFix(finding).requiresReview, true);
  assert.match(requireFix(finding).note ?? '', /for\.\.\.of loop now closes its iterator/);
  assert.match(applied(source, finding.fix), /return await response\.json\(\);/);
});
