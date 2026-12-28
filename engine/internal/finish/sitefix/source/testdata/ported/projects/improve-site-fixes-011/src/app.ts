import { Queue } from 'bullmq';
export async function run(queue: Queue, loose: any) {
  for (const id of loose) {
    await queue.add('any', { id });
  }
}
