---
section: Changed
---

- Performance rule `queue-add-in-loop` now also reports per-item bee-queue `createJob(...).save()`, pg-boss `send`, SQS v3 `SendMessageCommand`/`sendMessage` and kafkajs `producer.send` calls, and points to each library's batch call. FIFO SQS messages and keyed Kafka messages are contextual.
- Reliability rule `retry-without-backoff` now also reports job retry options that retry immediately: BullMQ and bull `attempts` without `backoff`, bee-queue `.retries(n)` without `.backoff(...)`, and pg-boss `retryLimit` without `retryDelay` or `retryBackoff`.
