import { Queue } from 'bullmq';
export async function run(queue: Queue, ids: string[]) {
  for (const id of ids) {
    // One job per id, retried by the worker.
    await queue.add('job', { id }); // ids are unique
  }
  let queued = 0;
  for (const id of ids) {
    // Normalized so the worker sees one spelling.
    const key = id.toLowerCase();
    await queue.add('job', { key });
    queued++;
  }
}
