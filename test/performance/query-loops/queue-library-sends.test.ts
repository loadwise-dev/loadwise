import assert from 'node:assert/strict';
import test from 'node:test';
import { lint, requireContextualReason } from '../helpers.js';
import type { Finding } from '../../../lib/shared/types.js';

const files = {
  'node_modules/bee-queue/index.d.ts': `
    export declare class Job { retries(count: number): Job; save(): Promise<Job>; }
    declare class BeeQueue { createJob(data: object): Job; saveAll(jobs: Job[]): Promise<void>; }
    export default BeeQueue;
  `,
  'node_modules/pg-boss/index.d.ts': `
    declare class PgBoss {
      send(name: string, data?: object, options?: object): Promise<string | null>;
      insert(name: string, jobs: object[]): Promise<void>;
    }
    export default PgBoss;
  `,
  'node_modules/@aws-sdk/client-sqs/index.d.ts': `
    export declare class SQSClient { send(command: object): Promise<unknown>; }
    export declare class SQS { sendMessage(input: object): Promise<unknown>; }
    export declare class SendMessageCommand { constructor(input: object); }
    export declare class SendMessageBatchCommand { constructor(input: object); }
  `,
  'node_modules/kafkajs/index.d.ts': `
    type Sender = { send(record: { topic: string; messages: object[] }): Promise<void> };
    export type Producer = Sender & { connect(): Promise<void> };
  `,
  'node_modules/other/index.d.ts': `export declare class Client { send(name: string, data?: object): Promise<void>; }`,
};

const imports = [
  "import BeeQueue from 'bee-queue';",
  "import PgBoss from 'pg-boss';",
  "import { SQS, SQSClient, SendMessageBatchCommand, SendMessageCommand } from '@aws-sdk/client-sqs';",
  "import type { Producer } from 'kafkajs';",
  "import { Client } from 'other';",
];
const parameters = 'bee: BeeQueue, boss: PgBoss, client: SQSClient, sqs: SQS, producer: Producer, other: Client';

function check(...body: string[]) {
  const source = [
    ...imports,
    `export async function run(${parameters}, ids: string[], chunks: string[][]) {`,
    ...body,
    '}',
  ];
  return lint(source.join('\n'), files).filter((finding: Finding) => finding.ruleId === 'queue-add-in-loop');
}

test('reports per-item bee-queue, pg-boss, SQS v3 and kafkajs sends, with their batch calls', () => {
  const findings = check(
    '  for (const id of ids) await bee.createJob({ id }).save();',
    "  for (const id of ids) await boss.send('job', { id });",
    "  for (const id of ids) await client.send(new SendMessageCommand({ QueueUrl: 'q', MessageBody: id }));",
    "  for (const id of ids) await sqs.sendMessage({ QueueUrl: 'q', MessageBody: id });",
    "  for (const id of ids) await producer.send({ topic: 't', messages: [{ value: id }] });",
  );
  assert.deepEqual(
    findings.map((finding: Finding) => [finding.line, finding.contextualReason, finding.fix]),
    [7, 8, 9, 10, 11].map((line) => [line, undefined, undefined]),
  );
  const batches = [/saveAll/, /boss\.insert/, /SendMessageBatchCommand/, /SendMessageBatchCommand/, /sendBatch/];
  batches.forEach((batch, index) => assert.match(findings[index].message, batch));
});

test('reports FIFO SQS messages and keyed Kafka messages as contextual', () => {
  const findings = check(
    "  for (const id of ids) await client.send(new SendMessageCommand({ QueueUrl: 'q', MessageBody: id, MessageGroupId: id }));",
    "  for (const id of ids) await producer.send({ topic: 't', messages: [{ key: id, value: id }] });",
  );
  assert.equal(findings.length, 2);
  assert.match(requireContextualReason(findings[0]), /MessageGroupId/);
  assert.match(requireContextualReason(findings[1]), /key/);
});

test('skips batch calls, chunked sends, other libraries and sends outside loops', () => {
  const findings = check(
    '  await bee.saveAll(ids.map((id) => bee.createJob({ id })));',
    "  await boss.insert('job', ids.map((id) => ({ data: { id } })));",
    "  for (const chunk of chunks) await client.send(new SendMessageBatchCommand({ QueueUrl: 'q', Entries: chunk.map((id) => ({ Id: id, MessageBody: id })) }));",
    "  for (const chunk of chunks) await producer.send({ topic: 't', messages: chunk.map((value) => ({ value })) });",
    "  for (const id of ids) await other.send('job', { id });",
    "  for (const name of ['a', 'b']) await boss.send(name, {});",
    "  await boss.send('once', {});",
  );
  assert.equal(findings.length, 0);
});

test('reads quoted ordering keys and treats a dynamic key as unknown', () => {
  const findings = check(
    '  const group = String(ids.length);',
    "  for (const id of ids) await client.send(new SendMessageCommand({ QueueUrl: 'q', MessageBody: id, 'MessageGroupId': id }));",
    "  for (const id of ids) await producer.send({ topic: 't', messages: [{ 'key': id, value: id }] });",
    "  for (const id of ids) await producer.send({ topic: 't', messages: [{ [group]: id, value: id }] });",
  );
  assert.equal(findings.length, 3);
  for (const finding of findings) requireContextualReason(finding);
});

test('skips Kafka records a spread can override and literals of several messages', () => {
  const findings = check(
    "  const batch = { topic: 't', messages: ids.map((value) => ({ value })) };",
    "  for (const id of ids) await producer.send({ topic: 't', messages: [{ value: id }], ...batch });",
    "  for (const id of ids) await producer.send({ topic: 't', messages: [{ value: id }, { value: `${id}-copy` }] });",
    "  for (const id of ids) await producer.send({ topic: 't', messages: [] });",
  );
  assert.equal(findings.length, 0);
});
