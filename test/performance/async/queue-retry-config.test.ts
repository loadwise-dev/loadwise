import assert from 'node:assert/strict';
import { test } from 'node:test';
import { lint, requireContextualReason } from '../helpers.js';
import { scanWithFixes } from '../site-fix-helpers.js';
import type { Finding } from '../../../lib/shared/types.js';

const files = {
  'node_modules/bullmq/index.d.ts': `export declare class Queue { constructor(name: string, options?: object); add(name: string, data: object, options?: object): Promise<unknown>; }`,
  'node_modules/bee-queue/index.d.ts': `
    export declare class Job {
      retries(count: number): Job;
      backoff(strategy: string, delay?: number): Job;
      save(): Promise<Job>;
    }
    declare class BeeQueue { createJob(data: object): Job; }
    export default BeeQueue;
  `,
  'node_modules/pg-boss/index.d.ts': `declare class PgBoss { send(name: string, data?: object, options?: object): Promise<string | null>; }
export default PgBoss;`,
};

function check(...lines: string[]) {
  return lint(lines.join('\n'), files).filter((finding: Finding) => finding.ruleId === 'retry-without-backoff');
}

test('reports BullMQ attempts without backoff, contextual when the queue defaults are not visible', () => {
  const findings = check(
    "import { Queue } from 'bullmq';",
    "const queueName = 'mail'; const mail = new Queue(queueName);",
    'export async function run(injected: Queue) {',
    "  await mail.add('send', {}, { attempts: 3 });",
    "  await injected.add('send', {}, { attempts: 5 });",
    '}',
  );
  assert.deepEqual(
    findings.map((finding: Finding) => finding.line),
    [4, 5],
  );
  assert.equal(findings[0].contextualReason, undefined);
  assert.match(requireContextualReason(findings[1]), /defaultJobOptions/);
});

test('skips BullMQ jobs with backoff, a single attempt, queue default backoff or attempts in the data', () => {
  const findings = check(
    "import { Queue } from 'bullmq';",
    "const mail = new Queue('mail', { defaultJobOptions: { backoff: { type: 'exponential', delay: 1000 } } });",
    "const plain = new Queue('plain');",
    'declare const shared: object;',
    'export async function run() {',
    "  await mail.add('send', {}, { attempts: 3 });",
    "  await plain.add('send', {}, { attempts: 3, backoff: 1000 });",
    "  await plain.add('send', {}, { attempts: 1 });",
    "  await plain.add('send', { attempts: 3 });",
    "  await plain.add('send', {}, { ...shared, attempts: 3 });",
    '}',
  );
  assert.equal(findings.length, 0);
});

test('reports a bee-queue retries chain saved without backoff', () => {
  const findings = check(
    "import BeeQueue from 'bee-queue';",
    'export async function run(queue: BeeQueue) {',
    '  await queue.createJob({}).retries(3).save();',
    "  await queue.createJob({}).retries(3).backoff('exponential', 1000).save();",
    '  const job = queue.createJob({}).retries(3);',
    '  await queue.createJob({}).retries(0).save();',
    '  return job;',
    '}',
  );
  assert.deepEqual(
    findings.map((finding: Finding) => [finding.line, finding.contextualReason]),
    [[3, undefined]],
  );
});

test('reports pg-boss retryLimit without retryDelay or retryBackoff as contextual', () => {
  const findings = check(
    "import PgBoss from 'pg-boss';",
    'export async function run(boss: PgBoss) {',
    "  await boss.send('job', {}, { retryLimit: 3 });",
    "  await boss.send('job', {}, { retryLimit: 3, retryBackoff: true });",
    "  await boss.send('job', {}, { retryLimit: 3, retryDelay: 30 });",
    "  await boss.send('job', {}, { retryLimit: 0 });",
    '}',
  );
  assert.deepEqual(
    findings.map((finding: Finding) => finding.line),
    [3],
  );
  assert.match(requireContextualReason(findings[0]), /createQueue/);
});

test('reads quoted option keys and skips options with a dynamic key', () => {
  const findings = check(
    "import { Queue } from 'bullmq';",
    "const plain = new Queue('plain');",
    "const quoted = new Queue('quoted', { 'defaultJobOptions': { 'backoff': 1000 } });",
    'declare const key: string;',
    'export async function run() {',
    "  await plain.add('send', {}, { attempts: 3, 'backoff': 1000 });",
    "  await plain.add('send', {}, { attempts: 3, [key]: 1000 });",
    "  await quoted.add('send', {}, { 'attempts': 3 });",
    "  await plain.add('send', {}, { 'attempts': 3 });",
    '}',
  );
  assert.deepEqual(
    findings.map((finding: Finding) => [finding.line, finding.contextualReason]),
    [[9, undefined]],
  );
});

test('treats a job name typed as a union of string literals as the name', () => {
  const findings = check(
    "import { Queue } from 'bullmq';",
    "const plain = new Queue('plain');",
    "export async function run(name: 'welcome' | 'receipt') {",
    '  await plain.add(name, { attempts: 3 }, { backoff: 1000 });',
    '  await plain.add(name, {}, { attempts: 3 });',
    '}',
  );
  assert.deepEqual(
    findings.map((finding: Finding) => finding.line),
    [5],
  );
});

test('a queue held by a binding that may be reassigned is contextual', () => {
  const findings = check(
    "import { Queue } from 'bullmq';",
    "let mail = new Queue('mail');",
    'export function swap(next: Queue) { mail = next; }',
    'export class Jobs {',
    "  private queue = new Queue('jobs');",
    "  private readonly fixed = new Queue('fixed');",
    '  async run() {',
    "    await mail.add('send', {}, { attempts: 3 });",
    "    await this.queue.add('send', {}, { attempts: 3 });",
    "    await this.fixed.add('send', {}, { attempts: 3 });",
    '  }',
    '}',
  );
  assert.deepEqual(
    findings.map((finding: Finding) => [finding.line, Boolean(finding.contextualReason)]),
    [
      [8, true],
      [9, true],
      [10, false],
    ],
  );
});

test('offers no catch-block wait for a queue job inside a retry loop', (context) => {
  const source = [
    "import { Queue } from 'bullmq';",
    "const mail = new Queue('mail');",
    'export async function run() {',
    '  for (let attempt = 0; attempt < 3; attempt++) {',
    "    try { return await mail.add('send', {}, { attempts: 3 }); } catch (error) { console.warn(error); }",
    '  }',
    '}',
  ].join('\n');
  const findings = scanWithFixes(context, { ...files, 'src/app.ts': source }).findings.filter(
    (finding) => finding.ruleId === 'retry-without-backoff',
  );
  assert.equal(findings.length, 1);
  assert.equal(findings[0].fix, undefined);
});
