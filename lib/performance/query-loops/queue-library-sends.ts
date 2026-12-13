import { ts } from '../../shared/analysis/compiler.js';
import { modulePathOf } from '../analysis/call-syntax.js';
import { staticPropertyName } from '../../shared/analysis/ast-semantics.js';
import type { CallExpression, Expression, PropertyAccessExpression } from 'typescript';
import type { PerformanceRuleContext } from '../../shared/types.js';

const BEE_QUEUE_PACKAGES = ['bee-queue', '@types/bee-queue'];
const PG_BOSS_PACKAGES = ['pg-boss'];
const SQS_PACKAGES = ['@aws-sdk/client-sqs'];
const KAFKAJS_MODULE = 'kafkajs/';
// Keys that pin a message to one ordered stream, so the loop may be keeping a deliberate order.
const SQS_ORDERING_KEYS = new Set(['MessageGroupId']);
const KAFKA_ORDERING_KEYS = new Set(['key', 'partition']);

// One job or message enqueued by a queue library other than BullMQ, with the call that batches it.
interface LibrarySend {
  library: string;
  unit: 'job' | 'message';
  roundTrip: string;
  batch: string;
  contextualReason?: string;
}

const BEE_QUEUE: LibrarySend = {
  library: 'bee-queue',
  unit: 'job',
  roundTrip: 'its own Redis round trip',
  batch: '`queue.saveAll(jobs)`',
};

const PG_BOSS: LibrarySend = {
  library: 'pg-boss',
  unit: 'job',
  roundTrip: 'its own database insert',
  batch: '`boss.insert(name, jobs)` (pg-boss 10 and later; `boss.insert(jobs)` before 10)',
};

const SQS: LibrarySend = {
  library: 'SQS',
  unit: 'message',
  roundTrip: 'its own HTTPS request',
  batch: '`SendMessageBatchCommand` (up to 10 messages per call)',
};

const KAFKAJS: LibrarySend = {
  library: 'kafkajs',
  unit: 'message',
  roundTrip: 'its own produce request to the broker',
  batch: 'one `send` with all the messages in `messages`, or `producer.sendBatch`',
};

const SQS_ORDERING_REASON =
  'The message has a `MessageGroupId`, or its input is not visible: a FIFO queue keeps order per group, and a loop may be sending one message at a time on purpose. `SendMessageBatchCommand` keeps the order of messages within one batch.';
const KAFKA_ORDERING_REASON =
  'The message has a `key` or `partition`, or its shape is not visible: per-key order may be why the loop sends one message at a time. One `send` keeps the order of the messages it carries.';

// `object` is a literal whose own keys are all visible and none is in `keys`. A quoted key counts
// by its value; a spread or a dynamic computed key makes the keys unknown.
function lacksKeys(object: Expression | undefined, keys: ReadonlySet<string>): boolean {
  if (!object) return false;
  const literal = ts.skipOuterExpressions(object);
  if (!ts.isObjectLiteralExpression(literal)) return false;
  return literal.properties.every((property) => {
    if (ts.isSpreadAssignment(property)) return false;
    const name = staticPropertyName(property.name);
    return name !== undefined && !keys.has(name);
  });
}

// `queue.createJob(data).save()` or `job.save()` on a bee-queue Job.
function beeQueueSend(callee: PropertyAccessExpression, context: PerformanceRuleContext) {
  if (callee.name.text !== 'save') return;
  return context.isPackageType(callee.expression, BEE_QUEUE_PACKAGES, ['Job']) ? BEE_QUEUE : undefined;
}

function pgBossSend(callee: PropertyAccessExpression, context: PerformanceRuleContext) {
  if (callee.name.text !== 'send') return;
  return context.isPackageType(callee.expression, PG_BOSS_PACKAGES, ['PgBoss']) ? PG_BOSS : undefined;
}

// SDK v3: `client.send(new SendMessageCommand(input))` on an SQSClient, or `sqs.sendMessage(input)`
// on the aggregated SQS client.
function sqsInput(call: CallExpression, callee: PropertyAccessExpression, context: PerformanceRuleContext) {
  const [argument] = call.arguments;
  if (!argument) return;
  const name = callee.name.text;
  if (name === 'sendMessage' && context.isPackageType(callee.expression, SQS_PACKAGES, ['SQS'])) return { argument };
  if (name !== 'send' || !context.isPackageType(callee.expression, SQS_PACKAGES, ['SQSClient'])) return;
  if (!context.isPackageType(argument, SQS_PACKAGES, ['SendMessageCommand'])) return;
  const command = ts.skipOuterExpressions(argument);
  return { argument: ts.isNewExpression(command) ? command.arguments?.[0] : undefined };
}

function sqsSend(call: CallExpression, callee: PropertyAccessExpression, context: PerformanceRuleContext) {
  const input = sqsInput(call, callee, context);
  if (!input) return;
  return lacksKeys(input.argument, SQS_ORDERING_KEYS) ? SQS : { ...SQS, contextualReason: SQS_ORDERING_REASON };
}

// `producer.send({ topic, messages: [message] })`: a one-message array literal built per item. A
// `messages` collection built elsewhere is a chunk, and a literal of several messages is already a
// batch. A spread could replace `messages`, so a record with one is skipped.
function kafkaSend(call: CallExpression, callee: PropertyAccessExpression, context: PerformanceRuleContext) {
  if (callee.name.text !== 'send') return;
  const declaration = context.checker.getResolvedSignature(call)?.declaration;
  if (!declaration || !modulePathOf(declaration)?.startsWith(KAFKAJS_MODULE)) return;
  const record = call.arguments[0] && ts.skipOuterExpressions(call.arguments[0]);
  if (!record || !ts.isObjectLiteralExpression(record) || record.properties.some(ts.isSpreadAssignment)) return;
  const messages = record.properties.find(
    (property) => ts.isPropertyAssignment(property) && staticPropertyName(property.name) === 'messages',
  );
  if (!messages || !ts.isPropertyAssignment(messages)) return;
  const list = ts.skipOuterExpressions(messages.initializer);
  if (!ts.isArrayLiteralExpression(list) || list.elements.length !== 1) return;
  const [message] = list.elements;
  if (ts.isSpreadElement(message)) return;
  return lacksKeys(message, KAFKA_ORDERING_KEYS) ? KAFKAJS : { ...KAFKAJS, contextualReason: KAFKA_ORDERING_REASON };
}

// The library a per-item send belongs to, when it is bee-queue, pg-boss, SQS v3 or kafkajs.
function librarySend(call: CallExpression, context: PerformanceRuleContext): LibrarySend | undefined {
  const callee = call.expression;
  if (!ts.isPropertyAccessExpression(callee)) return;
  return (
    beeQueueSend(callee, context) ??
    pgBossSend(callee, context) ??
    sqsSend(call, callee, context) ??
    kafkaSend(call, callee, context)
  );
}

function librarySendMessage(send: LibrarySend, callee: Expression): string {
  return `\`${callee.getText()}()\` sends one ${send.library} ${send.unit} per item, and each call is ${send.roundTrip}. Collect the ${send.unit}s and send them with ${send.batch}. Ignore if a later ${send.unit} needs the earlier one's result or id.`;
}

export { librarySend, librarySendMessage };
