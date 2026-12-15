import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import { tempDirectory } from '../../shared/temp-project.js';
import { lint } from '../helpers.js';
import { loadQueryPolicy } from '../../../lib/performance/query-loops/query-policy.js';
import { scanWithFixes } from '../site-fix-helpers.js';
import type { Finding } from '../../../lib/shared/types.js';
import type { PerformancePolicy } from '../../../lib/performance/types/performance-policy.js';

const rule = 'floating-promise';
const header = `declare function sendEmail(to: string): Promise<void>;
declare function trackEvent(name: string): Promise<void>;
declare function syncValue(): number;
declare const items: string[];
declare const maybe: Promise<void> | undefined;
interface Thenable { then(onFulfilled: () => void): void }
declare function thenable(): Thenable;
`;

function reported(body: string, policy?: PerformancePolicy): Finding[] {
  return lint(header + body, {}, policy).filter((finding: Finding) => finding.ruleId === rule);
}

test('a promise-returning call used as a statement in an async function is reported', () => {
  const [finding] = reported(`export async function signup(email: string) {
  sendEmail(email);
}`);
  assert.equal(finding.line, 9);
  assert.match(
    finding.message,
    /^`sendEmail\(\)` returns a promise that is neither awaited nor given a rejection handler/,
  );
});

test('a request handler that is not async is covered by its request and response parameters', () => {
  assert.equal(reported(`export function handle(req: object, res: object) {\n  sendEmail('a');\n}`).length, 1);
  assert.equal(reported(`export function build(req: object) {\n  sendEmail('a');\n}`).length, 0);
  assert.equal(reported(`export function helper(value: object) {\n  sendEmail('a');\n}`).length, 0);
});

test('thenables, unions with undefined and .then without a rejection handler are reported', () => {
  assert.equal(reported(`export async function run() {\n  thenable();\n}`).length, 1);
  assert.equal(reported(`export async function run() {\n  maybe;\n}`).length, 0, 'not a call');
  assert.equal(reported(`export async function run() {\n  sendEmail('a').then(() => 1);\n}`).length, 1);
  assert.equal(
    reported(`export async function run() {\n  sendEmail('a').catch(() => 1).finally(() => 1);\n}`).length,
    0,
  );
  assert.equal(reported(`export async function run() {\n  sendEmail('a').finally(() => 1);\n}`).length, 1);
});

test('an earlier catch does not handle a later callback rejection', () => {
  for (const tail of [".then(() => sendEmail('b'))", '.finally(() => { throw new Error(); })']) {
    const chain = "sendEmail('a').catch(() => 1)" + tail;
    assert.equal(reported(`export async function run() { ${chain}; }`).length, 1);
    assert.equal(reported(`export async function run() { ${chain}.catch(() => 1); }`).length, 0);
  }
});

test('missing and nullish promise rejection handlers leave the rejection unhandled', () => {
  const body = `export async function run() {
    const disabledHandler = null;
    sendEmail('a').catch();
    sendEmail('a').catch(undefined);
    sendEmail('a').catch((null));
    sendEmail('a').catch(disabledHandler);
    sendEmail('a').then(() => 1, undefined);
    sendEmail('a').then(() => 1, void 0);
    sendEmail('a').catch().then(undefined, console.error);
    sendEmail('a').catch(console.error).catch();
  }`;
  assert.deepEqual(
    reported(body).map((finding: Finding) => finding.line),
    [10, 11, 12, 13, 14, 15],
  );
});

test('await, return, void, assignment, arguments, catch and two-argument then are quiet', () => {
  const quiet = [
    "await sendEmail('a');",
    "return sendEmail('a');",
    "void sendEmail('a');",
    "const pending = sendEmail('a'); await pending;",
    "await Promise.all([sendEmail('a')]);",
    "sendEmail('a').catch(() => undefined);",
    "sendEmail('a').then(() => 1, () => 2);",
    "sendEmail('a').then(() => 1).catch(() => 2);",
    'syncValue();',
  ];
  for (const statement of quiet) {
    assert.deepEqual(reported(`export async function run() {\n  ${statement}\n}`), [], statement);
  }
});

test('a synchronous function, top-level code and a callback of a synchronous function are quiet', () => {
  assert.deepEqual(reported("export function run() {\n  sendEmail('a');\n}"), []);
  assert.deepEqual(reported("sendEmail('a');"), []);
  assert.deepEqual(reported("export function run() {\n  items.map(() => sendEmail('a'));\n}"), []);
});

test('a helper listed under fireAndForget in the policy is quiet', () => {
  const body = "export async function run() {\n  trackEvent('x');\n  sendEmail('a');\n}";
  const policy = { fireAndForget: ['trackEvent'] };
  assert.deepEqual(
    reported(body, policy).map((finding: Finding) => finding.line),
    [10],
  );
  assert.equal(reported(body).length, 2);
});

test('test files are quiet', (context) => {
  const source = `${header}export async function run() {
  sendEmail('a');
}`;
  const { findings } = scanWithFixes(context, { 'service.ts': source, 'service.spec.ts': source });
  const files = findings
    .filter((finding) => finding.ruleId === rule)
    .map((finding) => path.basename(finding.file ?? ''));
  assert.deepEqual(files, ['service.ts']);
});

test('forEach with an async callback that awaits is reported', () => {
  const [finding] = reported(`export async function run() {
  items.forEach(async (item) => {
    await sendEmail(item);
  });
}`);
  assert.equal(finding.line, 9);
  assert.match(finding.message, /^`forEach` ignores the promises its async callback returns/);
});

test('forEach with an async callback that awaits is reported on an untyped receiver', () => {
  const sources = [
    'export async function run(xs: any) {\n  xs.forEach(async (x: string) => { await sendEmail(x); });\n}',
    'export function run(xs: any) {\n  xs.forEach(async (x: string) => { await sendEmail(x); });\n}',
  ];
  for (const source of sources) assert.equal(reported(source).length, 1, source);
});

test('JavaScript forEach on an untyped receiver reports without suggesting a loop conversion', (context) => {
  const source = `export async function process(items) {
  items.forEach(async (item) => { await item.save(); });
}`;
  const { findings } = scanWithFixes(context, { 'service.js': source });
  const findingsForRule = findings.filter((finding) => finding.ruleId === rule);
  assert.equal(findingsForRule.length, 1);
  assert.match(findingsForRule[0].message, /untyped receiver/);
  assert.equal(findingsForRule[0].fix, undefined);
});

test('forEach on an untyped receiver stays quiet without an awaiting async callback or when awaited', () => {
  const quiet = [
    'export async function run(xs: any) {\n  xs.forEach((x: string) => { sendEmail(x).catch(() => 0); });\n}',
    'export async function run(xs: any) {\n  xs.forEach(async (x: string) => syncValue());\n}',
    'export async function run(xs: any) {\n  await xs.forEach(async (x: string) => { await sendEmail(x); });\n}',
    'export async function run(xs: any) {\n  const done = xs.forEach(async (x: string) => { await sendEmail(x); });\n  return done;\n}',
  ];
  for (const source of quiet) assert.deepEqual(reported(source), [], source);
});

test('a plain forEach callback is judged by the function that calls forEach', () => {
  const [finding, ...rest] = reported(`export async function notifyAll() {
  items.forEach((item) => {
    sendEmail(item);
  });
}`);
  assert.equal(rest.length, 0);
  assert.equal(finding.line, 10);
  const quiet = [
    'export function notifyAll() {\n  items.forEach((item) => { sendEmail(item); });\n}',
    'export async function notifyAll() {\n  items.forEach((item) => { sendEmail(item).catch(() => 0); });\n}',
    'export async function notifyAll() {\n  items.forEach(function* (item) { sendEmail(item); });\n}',
    'class Later { forEach(callback: () => void) { setTimeout(callback); } }\nexport async function notifyAll(later: Later) {\n  later.forEach(() => { sendEmail(1); });\n}',
  ];
  for (const source of quiet) assert.deepEqual(reported(source), [], source);
});

test('a project helper named PromisePrototypeThen can still float a promise', () => {
  const source = `function PromisePrototypeThen(promise: Promise<void>, ..._values: unknown[]) {
  return promise;
}
export async function run() {
  PromisePrototypeThen(sendEmail('a'), () => 1, () => 2);
  PromisePrototypeThen(sendEmail('b'), undefined, 'unused value');
}`;
  assert.equal(reported(source).length, 2);
});

test('forEach with a synchronous callback, an async callback without await, or a for-of loop is quiet', () => {
  assert.deepEqual(reported('export async function run() {\n  items.forEach((item) => syncValue());\n}'), []);
  assert.deepEqual(reported('export async function run() {\n  items.forEach(async (item) => syncValue());\n}'), []);
  assert.deepEqual(
    reported('export async function run() {\n  for (const item of items) await sendEmail(item);\n}'),
    [],
  );
  assert.deepEqual(
    reported(
      'declare const lookup: { forEach(callback: (value: number) => void): void };\nexport async function run() {\n  lookup.forEach(async (value) => { await sendEmail(String(value)); });\n}',
    ),
    [],
  );
});

test('the policy loader accepts a list of helper names and rejects anything else', (context) => {
  const directory = tempDirectory(context, 'loadwise-policy-');
  const load = (policy: unknown) => {
    const filename = path.join(directory, 'policy.json');
    fs.writeFileSync(filename, JSON.stringify(policy));
    return loadQueryPolicy(filename);
  };
  assert.deepEqual(load({ fireAndForget: ['trackEvent'] }).fireAndForget, ['trackEvent']);
  assert.throws(() => load({ fireAndForget: [] }), /fireAndForget requires a nonempty array/);
  assert.throws(() => load({ fireAndForget: ['not a name'] }), /fireAndForget requires a nonempty array/);
  assert.throws(() => load({ fireAndForget: 'trackEvent' }), /fireAndForget requires a nonempty array/);
});

test('a builder method that returns its own receiver type is quiet', () => {
  const builder = `interface Builder extends PromiseLike<void> { set(name: string): Builder; send(): Promise<void> }
declare const builder: Builder;\n`;
  assert.deepEqual(reported(`${builder}export async function run() {\n  builder.set('a');\n}`), []);
  assert.equal(reported(`${builder}export async function run() {\n  builder.send();\n}`).length, 1);
});

test('an unawaited Prisma model call says the lazy query never runs', () => {
  const files = {
    'node_modules/@prisma/client/index.d.ts': `export interface UserDelegate { create(args: object): Promise<object> }
export declare class PrismaClient { user: UserDelegate }`,
  };
  const source = `import { PrismaClient } from '@prisma/client';
declare const prisma: PrismaClient;
export async function signup() {
  prisma.user.create({ data: {} });
}`;
  const [finding] = lint(source, files).filter((candidate) => candidate.ruleId === rule);
  assert.match(finding.message, /^`create\(\)` returns a lazy PrismaPromise, so this query never runs/);
  assert.doesNotMatch(finding.message, /mark it with `void`/);
});

function contextualReasons(body: string): (string | undefined)[] {
  return reported(body).map((finding: Finding) => finding.contextualReason);
}

test('floating calls follow a literal flag through a re-export only when it skips the unguarded await', () => {
  const files = {
    'entry.ts': "export { record as publish } from './helper';",
    'helper.ts': `
      declare function delay(): Promise<void>;
      declare function logger(): { warn(e: unknown): void };
      export const record = async (options = { pause: true }) => {
        const log = logger();
        if (options.pause) await delay();
        try { await delay(); return true; }
        catch (e) { log.warn(e); return false; }
      };
    `,
  };
  const findings = lint(
    `
    import { publish } from './entry';
    export async function run(dynamic: boolean) {
      publish({ pause: false });
      publish({ 'pause': false });
      publish({ pause: true });
      publish({ pause: dynamic });
      publish();
      publish({ pause: false, ...{ pause: true } });
      publish({ get pause() { return false; } });
    }`,
    files,
  ).filter((finding) => finding.ruleId === rule);
  assert.equal(findings.length, 7);
  assert.match(findings[0].contextualReason ?? '', /literal option/);
  assert.equal(findings[1].contextualReason, findings[0].contextualReason);
  assert.ok(findings.slice(2).every((finding) => !finding.contextualReason));
});

test('a disabled branch does not contain an independently failing logger factory', () => {
  for (const factory of [
    'declare function logger(): any;',
    'declare function logger(): { warn(): void; then: (resolve: Function, reject: Function) => void };',
    'function logger(): { warn(): void } { throw Error("missing config"); }',
    'function logger(): { warn(): void }; function logger(): { warn(): void } { throw Error(); }',
    'declare function logger(): never;',
    'function logger() { return { warn(): void { throw Error("failed"); } }; }',
    'function logger() { return { get warn(): () => void { throw Error("failed"); } }; }',
  ]) {
    assert.deepEqual(
      contextualReasons(`
      ${factory}
      const record = async (options: { pause: boolean }) => {
        const log = logger();
        if (options.pause) await sendEmail("first");
        try { await sendEmail("guarded"); } catch { log.warn(); }
      };
      export async function run() { record({ pause: false }); }
    `),
      [undefined],
      factory,
    );
  }
});

test('synchronous recovery calls can reject the helper, including arguments to diagnostics', () => {
  const check = (action: string) =>
    contextualReasons(`
    declare function logger(): { warn(message: string): void };
    function formatError(error: unknown): string { throw Error("format failed"); }
    function fallback(): string { try { throw Error(); } catch { return "failed"; } }
    const record = async (options: { pause: boolean }) => {
      const log = logger();
      if (options.pause) await sendEmail("first");
      try { await sendEmail("guarded"); } catch (error) { ${action} }
    };
    export async function run() { record({ pause: false }); }
  `);
  assert.deepEqual(check('log.warn(formatError(error));'), [undefined]);
  assert.deepEqual(check('formatError(error); log.warn("failed");'), [undefined]);
  assert.match(check('log.warn(fallback());')[0] ?? '', /literal option/);
  assert.match(check('log.warn("failed");')[0] ?? '', /literal option/);
});

test('recovery can throw through immediate calls, constructors, getters and a shadowed Promise', () => {
  for (const action of [
    '((): void => { throw Error(); })();',
    'new Failure();',
    'return status.message;',
    'await Promise.resolve();',
  ]) {
    assert.deepEqual(
      contextualReasons(`
      class Failure { constructor() { throw Error(); } }
      const status = { get message(): string { throw Error(); } };
      async function work(Promise: PromiseConstructor) {
        try { await sendEmail("first"); } catch { ${action} }
      }
      export async function run(source: PromiseConstructor) { work(source); }
    `),
      [undefined],
      action,
    );
  }
});

test('a dropped diagnostic promise is reported at the actual call that drops it', () => {
  const findings = reported(`
    declare function logger(): { warn(): Promise<void> };
    const record = async (options: { pause: boolean }) => {
      const log = logger();
      if (options.pause) await sendEmail("first");
      try { await sendEmail("guarded"); } catch { log.warn(); }
    };
    export async function run() { record({ pause: false }); }
  `);
  const primary = findings.filter((finding) => !finding.contextualReason);
  assert.equal(primary.length, 1);
  assert.match(primary[0].message, /warn\(\)/);
});

test('a disabled branch does not excuse independent failures or option mutation', () => {
  assert.deepEqual(
    contextualReasons(`
      let record = async (options: { pause: boolean }) => {
        if (options.pause) await sendEmail("first");
        try { await sendEmail("guarded"); } catch { return; }
      };
      record = async () => { await sendEmail("unguarded"); };
      export async function run() { record({ pause: false }); }
    `),
    [undefined],
  );
  for (const prefix of [
    'options.pause = true;',
    'await sendEmail("before");',
    'const result = syncValue();',
    'if (options.pause) await sendEmail("first");',
  ]) {
    assert.deepEqual(
      contextualReasons(`
      const record = async (options: { pause: boolean }) => {
        ${prefix}
        if (options.pause) await sendEmail("first");
        try { await sendEmail("guarded"); } catch { return false; }
      };
      export async function run() { record({ pause: false }); }
    `),
      [undefined],
      prefix,
    );
  }
});

test('a data property named then and a locally caught recovery do not escape the helper', () => {
  for (const body of [
    'try { return { then: 0 }; } catch { return null; }',
    'try { await sendEmail("first"); } catch { await Promise.resolve(); }',
    'try { await sendEmail("first"); } catch {} finally { await 0; }',
    'try { await sendEmail("first"); } catch { try { await sendEmail("retry"); } catch { return; } }',
    'try { await sendEmail("first"); } catch {} finally { try { await sendEmail("cleanup"); } catch {} }',
  ]) {
    const [reason] = contextualReasons(`
      async function work() { ${body} }
      export async function run() { work(); }
    `);
    assert.match(reason ?? '', /catches its own failures/, body);
  }
});

test('promise adoption distinguishes data fields from unknown or callable string indexes', () => {
  const check = (declaration: string) =>
    contextualReasons(`
    ${declaration}
    async function work() { try { await sendEmail("first"); } catch { return result; } }
    export async function run() { work(); }
  `);
  for (const declaration of [
    'class Status { then = 0; } const result = new Status();',
    'const result = { then: void 0 as void };',
    'const result = { ["then"]: 0 };',
    'declare const result: Record<string, number>;',
    'declare const result: Record<number, unknown>;',
  ])
    assert.match(check(declaration)[0] ?? '', /catches its own failures/, declaration);
  for (const declaration of [
    'declare const result: Record<string, unknown>;',
    'declare const result: Record<string, () => void>;',
    'interface Status { then: number; } const result: Status = { get then(): number { throw Error(); } };',
    'class Status { then = () => {}; } const result = new Status();',
    'const result = { ["then"]: (resolve: Function, reject: Function) => reject() };',
    'const result: object = Promise.reject(Error());',
  ])
    assert.deepEqual(check(declaration), [undefined], declaration);
});

test('a helper can reject again from recovery or cleanup, even when its first await was caught', () => {
  for (const end of [
    'catch { await sendEmail("retry"); }',
    'catch { return sendEmail("retry"); }',
    'catch { return; } finally { await sendEmail("cleanup"); }',
    'catch { return; } finally { return sendEmail("cleanup"); }',
    'catch { return forBackup ? sendEmail("retry") : false; }',
    'catch { return { then(resolve: Function, reject: Function) { reject(); } }; }',
    'catch { return { then: forBackup ? () => {} : 0 }; }',
    'catch { try { return sendEmail("retry"); } catch { return; } }',
    'catch { try { await sendEmail("retry"); } catch { throw Error(); } }',
    'catch { try { await sendEmail("retry"); } catch {} finally { await sendEmail("cleanup"); } }',
  ]) {
    assert.deepEqual(
      contextualReasons(`
      declare const forBackup: boolean;
      async function work() { try { await sendEmail("first"); } ${end} }
      export async function run() { work(); }
    `),
      [undefined],
      end,
    );
  }
});

test('a helper that returns a plain value inside its catching try is contextual', () => {
  const [reason] = contextualReasons(`async function touch(id: string) {
  try {
    await sendEmail(id);
    return true;
  } catch (error) {
    return false;
  }
}
export async function login(id: string) {
  touch(id);
}`);
  assert.ok(reason);
  assert.match(reason, /catches its own failures/);
});

test('a helper returning uninstalled fp-ts results from its try and catch is contextual', () => {
  const helper = (imports: string, success: string, failure: string) =>
    contextualReasons(`${imports}
class UserService {
  async updateUserLastLoggedOn(userUid: string) {
    try {
      await sendEmail(userUid);
      return ${success};
    } catch (e) {
      return ${failure};
    }
  }
}
export class AuthService {
  constructor(private usersService: UserService) {}
  async verify(userUid: string) {
    this.usersService.updateUserLastLoggedOn(userUid);
  }
}`);
  for (const [imports, success, failure] of [
    ["import * as E from 'fp-ts/Either';", 'E.right(true)', "E.left('USER_NOT_FOUND')"],
    ["import { left, right } from 'fp-ts/lib/Either';", 'right(true)', "left('USER_NOT_FOUND')"],
    ["import * as O from 'fp-ts/Option';", 'O.some(true)', 'O.some(false)'],
  ]) {
    assert.match(helper(imports, success, failure)[0] ?? '', /catches its own failures/, success);
  }
  for (const [imports, success] of [
    ["import * as E from 'fp-ts/TaskEither';", 'E.right(true)'],
    ["import * as E from 'fp-ts/Either';", 'E.fromTask(true)'],
    ["import * as E from './either';", 'E.right(true)'],
  ]) {
    assert.deepEqual(helper(imports, success, 'false'), [undefined], `${imports} ${success}`);
  }
});

test('Promise.resolve with no value or a plain value cannot reject and is quiet', () => {
  assert.equal(reported(`export async function run() {\n  Promise.resolve();\n  Promise.resolve(1);\n}`).length, 0);
  assert.equal(reported(`export async function run() {\n  Promise.resolve(sendEmail('a'));\n}`).length, 1);
});

test('a helper in an object literal that catches its own failures is contextual', () => {
  const helpers = [
    'const helpers = { touch: async (id: string) => { try { await sendEmail(id); } catch (error) { return; } } };',
    'const helpers = { async touch(id: string) { try { await sendEmail(id); } catch (error) { return; } } };',
  ];
  for (const declaration of helpers) {
    const [reason] = contextualReasons(
      `${declaration}\nexport async function login(id: string) {\n  helpers.touch(id);\n}`,
    );
    assert.ok(reason);
    assert.match(reason, /catches its own failures/, declaration);
  }
});

test('a helper that returns a promise from its try still escapes the catch and stays plain', () => {
  const [reason] = contextualReasons(`async function touch(id: string) {
  try {
    return sendEmail(id);
  } catch (error) {
    return undefined;
  }
}
export async function login(id: string) {
  touch(id);
}`);
  assert.equal(reason, undefined);
});

test('an unawaited call to a thin async forwarding wrapper is still reported at default level', () => {
  const [reason] = contextualReasons(`class Bus {
  async publish(topic: string) {
    await sendEmail(topic);
  }
}
export async function notify(bus: Bus) {
  bus.publish('created');
}`);
  assert.equal(reason, undefined);
});

test('an unawaited guard that can reject has no contextual reason', () => {
  const [reason] = contextualReasons(`async function assertOpen(id: string) {
  if (!id) throw new Error('closed');
  await sendEmail(id);
}
export async function update(id: string) {
  assertOpen(id);
}`);
  assert.equal(reason, undefined);
});

test('an unawaited publish on a pubsub receiver is contextual fire-and-forget fan-out', () => {
  const [reason] = contextualReasons(`class PubSub { async publish(topic: string) { await sendEmail(topic); } }
class TeamService {
  constructor(private readonly pubsub: PubSub) {}
  async addMember() {
    this.pubsub.publish('team/member_added');
  }
}`);
  assert.ok(reason);
  assert.match(reason, /pub\/sub or event bus/);
});

test('an unawaited call on a receiver that is not an event bus stays plain', () => {
  const [reason] = contextualReasons(`class Mailer { async publish(topic: string) { await sendEmail(topic); } }
class TeamService {
  constructor(private readonly mailer: Mailer) {}
  async addMember() {
    this.mailer.publish('team/member_added');
  }
}`);
  assert.equal(reason, undefined);
});

test('a shorthand-method helper that catches its own failures is contextual when called as obj.method()', () => {
  const [reason] = contextualReasons(`const service = {
  async save(id: string) {
    try {
      await sendEmail(id);
    } catch (error) {
      return;
    }
  },
};
export async function run(id: string) {
  service.save(id);
}`);
  assert.ok(reason);
  assert.match(reason, /catches its own failures/);
});

test('untyped fs-extra and fs/promises calls without a callback or await are reported', () => {
  const fseSource = `import fse from 'fs-extra';
import { remove } from 'fs-extra';
import fsPromises from 'node:fs/promises';
export async function cleanup(filepath: string) {
  fse.remove(filepath);
  remove(filepath);
  fsPromises.unlink(filepath);
}`;
  assert.deepEqual(
    lint(fseSource)
      .filter((finding: Finding) => finding.ruleId === rule)
      .map((finding: Finding) => finding.line),
    [5, 6, 7],
  );
});

test('fs-extra sync, callback, stream, awaited, void, catch, and local helper controls stay quiet', () => {
  const quiet = `import fse from 'fs-extra';
import { remove as localRemove } from './local-fs';
export async function cleanup(filepath: string) {
  fse.removeSync(filepath);
  fse.remove(filepath, () => {});
  fse.createReadStream(filepath);
  await fse.remove(filepath);
  void fse.remove(filepath);
  fse.remove(filepath).catch(() => {});
  localRemove(filepath);
}`;
  assert.deepEqual(
    lint(quiet).filter((finding: Finding) => finding.ruleId === rule),
    [],
  );
});

test('untyped fs.promises, inline require, and unhandled chains on fs-extra calls are reported', () => {
  const source = `import fs from 'fs';
import { promises } from 'node:fs';
import fse from 'fs-extra';
export async function cleanup(filepath: string) {
  fs.promises.unlink(filepath);
  promises.mkdtempDisposable(filepath);
  require('fs-extra').remove(filepath);
  require('fs').promises.rm(filepath);
  fse.remove(filepath).then(() => {});
  fse.remove(filepath).finally(() => {});
  fse.remove(filepath).then(() => {}, () => {});
}`;
  assert.deepEqual(
    lint(source)
      .filter((finding: Finding) => finding.ruleId === rule)
      .map((finding: Finding) => finding.line),
    [5, 6, 7, 8, 9, 10],
  );
});

test('an untyped final fs-extra argument after the path may be a callback and stays quiet', () => {
  const quiet = `import fse from 'fs-extra';
export async function cleanup(filepath: string, done: any) {
  fse.remove(filepath, done);
}`;
  assert.deepEqual(
    lint(quiet).filter((finding: Finding) => finding.ruleId === rule),
    [],
  );
});

test('an optional fs-extra callback argument stays quiet', () => {
  const quiet = `import fse from 'fs-extra';
export async function cleanup(filepath: string, done?: (error: Error | null) => void) {
  fse.remove(filepath, done);
}`;
  assert.deepEqual(
    lint(quiet).filter((finding: Finding) => finding.ruleId === rule),
    [],
  );
});

test('fs-extra/esm imports are reported and a locally declared require is not treated as the module loader', () => {
  const source = `import { remove } from 'fs-extra/esm';
import fse from 'fs-extra/esm';
function require(name: string): any {
  return name;
}
export async function cleanup(filepath: string) {
  remove(filepath);
  fse.remove(filepath);
  require('fs-extra').remove(filepath);
}`;
  assert.deepEqual(
    lint(source)
      .filter((finding: Finding) => finding.ruleId === rule)
      .map((finding: Finding) => finding.line),
    [7, 8],
  );
});
