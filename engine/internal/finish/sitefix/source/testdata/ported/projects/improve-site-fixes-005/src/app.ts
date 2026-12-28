import { Queue } from 'bullmq';
export async function run(queue: Queue, ids: string[]) {
  let queued = 0;
  for (const id of /* all of them */ ids) {
    await queue.add('header', { id });
  }
  for (const id of ids) {
    await queue.add('call', /* payload */ { id });
  }
  for (const id of ids) {
    await queue.add('counter', { id });
    // counted for the log
    queued++;
  }
}
