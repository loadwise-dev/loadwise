---
id: queue-add-in-loop
title: queue-add-in-loop
description: "A job queue add runs once per item instead of one addBulk."
checker: performance
group: "Source checks"
impact: high
fixable: inline
---

## What it flags

A job or message is enqueued once per loop item, one round trip each, where the library has a batch call: BullMQ and bull `queue.add` (batch: `addBulk`), bee-queue `createJob(...).save()` (`saveAll`), pg-boss `send` (`insert`), SQS v3 `SendMessageCommand` and `sendMessage` (`SendMessageBatchCommand`), and kafkajs `producer.send` with a one-message array literal (one `send` with all messages, or `sendBatch`). Libraries are recognised from their types.

An SQS message with a `MessageGroupId` (FIFO) and a Kafka message with a `key` or `partition` are contextual, since per-group or per-key order may be why the loop sends one at a time; so is an SQS command or Kafka message whose input is not visible. A kafkajs `send` whose `messages` is built elsewhere, holds several messages, or can be replaced by a spread is not reported.

Not covered: agenda has no bulk insert API, amqplib `publish` and `sendToQueue` only write to a local buffer, and the AWS SDK v2 is out of support.

## How to review or fix

Collect the jobs or messages and send them in one batch call, unless a later job needs the earlier job's result or id. The inline fix rewrites a BullMQ loop into `addBulk`; the other libraries have no automatic fix.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "queue-add-in-loop": "off" }
}
```
