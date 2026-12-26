import { Queue } from 'bullmq';
export async function run(queue: Queue, ids: Set<string>, entries: Map<string, number>, generate: () => Generator<string>) {
  for (const id of ids) {
    await queue.add('set', { id });
  }
  for (const [key, value] of entries) {
    await queue.add('map', { key, value });
  }
  for (const id of generate()) {
    await queue.add('generated', { id });
  }
}
