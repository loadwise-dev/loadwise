import { Queue } from 'bullmq';
export async function run(queue: Queue, ids: string[], frozen: readonly string[], load: () => Promise<string[]>) {
  for (const id of ids) {
    await queue.add('array', { id });
  }
  for (const id of frozen) {
    await queue.add('readonly', { id });
  }
  for (const id of await load()) {
    await queue.add('loaded', { id });
  }
}
