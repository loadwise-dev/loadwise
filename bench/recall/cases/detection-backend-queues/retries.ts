// Job retry settings. Positives retry with no delay between attempts; negatives set a backoff or do not retry.
import { Queue } from 'bullmq';
import BeeQueue from 'bee-queue';
import PgBoss from 'pg-boss';

const reports = new Queue('reports');
const archives = new Queue('exports', { defaultJobOptions: { backoff: { type: 'exponential', delay: 2000 } } });
const resizes = new BeeQueue('resizes');
const boss = new PgBoss(process.env.DATABASE_URL ?? '');

export async function scheduleReport(reportId: string): Promise<void> {
  await reports.add('build', { reportId }, { attempts: 5 }); // expect: retry-without-backoff
  await reports.add('build', { reportId }, { attempts: 5, backoff: { type: 'exponential', delay: 1000 } }); // clean: retry-without-backoff
  await reports.add('build', { reportId }, { attempts: 1 }); // clean: retry-without-backoff
  await archives.add('build', { reportId }, { attempts: 5 }); // clean: retry-without-backoff
}

export async function scheduleResize(imageId: string): Promise<void> {
  await resizes.createJob({ imageId }).retries(3).save(); // expect: retry-without-backoff
  await resizes.createJob({ imageId }).retries(3).backoff('exponential', 1000).save(); // clean: retry-without-backoff
}

export async function scheduleSync(accountId: string): Promise<void> {
  await boss.send('sync', { accountId }, { retryLimit: 4 }); // expect: retry-without-backoff
  await boss.send('sync', { accountId }, { retryLimit: 4, retryBackoff: true, retryDelay: 30 }); // clean: retry-without-backoff
}
