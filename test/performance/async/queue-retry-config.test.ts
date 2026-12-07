import assert from 'node:assert/strict';
import { test } from 'node:test';
import { lint, requireContextualReason } from '../helpers.js';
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
    "const mail = new Queue('mail');",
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
