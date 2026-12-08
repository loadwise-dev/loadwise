// Fan-out of order events to job queues and brokers. Positives enqueue one item per call; negatives use the batch call or send a chunk.
import { Queue } from 'bullmq';
import BeeQueue from 'bee-queue';
import PgBoss from 'pg-boss';
import { Kafka } from 'kafkajs';
import { SQSClient, SendMessageBatchCommand, SendMessageCommand } from '@aws-sdk/client-sqs';

const QUEUE_URL = process.env.ORDERS_QUEUE_URL ?? '';
const emails = new Queue('emails');
const thumbnails = new BeeQueue('thumbnails');
const boss = new PgBoss(process.env.DATABASE_URL ?? '');
const producer = new Kafka({ brokers: ['localhost:9092'] }).producer();
const sqs = new SQSClient({});

export async function queueReceipts(orderIds: string[]): Promise<void> {
  for (const orderId of orderIds) {
    await emails.add('receipt', { orderId }); // expect: queue-add-in-loop
  }
  await emails.addBulk(orderIds.map((orderId) => ({ name: 'receipt', data: { orderId } }))); // clean: queue-add-in-loop
}

export async function queueThumbnails(imageIds: string[]): Promise<void> {
  for (const imageId of imageIds) {
    await thumbnails.createJob({ imageId }).save(); // expect: queue-add-in-loop
  }
  await thumbnails.saveAll(imageIds.map((imageId) => thumbnails.createJob({ imageId }))); // clean: queue-add-in-loop
}

export async function queueInvoices(invoiceIds: string[]): Promise<void> {
  for (const invoiceId of invoiceIds) {
    await boss.send('invoice', { invoiceId }); // expect: queue-add-in-loop
  }
  const jobs = invoiceIds.map((invoiceId) => ({ data: { invoiceId } }));
  await boss.insert('invoice', jobs); // clean: queue-add-in-loop
}

export async function publishOrders(orderIds: string[], chunks: string[][]): Promise<void> {
  for (const orderId of orderIds) {
    await sqs.send(new SendMessageCommand({ QueueUrl: QUEUE_URL, MessageBody: orderId })); // expect: queue-add-in-loop
  }
  for (const chunk of chunks) {
    const entries = chunk.map((orderId) => ({ Id: orderId, MessageBody: orderId }));
    await sqs.send(new SendMessageBatchCommand({ QueueUrl: QUEUE_URL, Entries: entries })); // clean: queue-add-in-loop
  }
}

export async function streamOrders(orderIds: string[], chunks: string[][]): Promise<void> {
  for (const orderId of orderIds) {
    await producer.send({ topic: 'orders', messages: [{ value: orderId }] }); // expect: queue-add-in-loop
  }
  for (const chunk of chunks) {
    await producer.send({ topic: 'orders', messages: chunk.map((value) => ({ value })) }); // clean: queue-add-in-loop
  }
}
