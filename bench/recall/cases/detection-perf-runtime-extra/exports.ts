import { execFile, execFileSync } from 'node:child_process';
import type { EventEmitter } from 'node:events';
import { promisify } from 'node:util';
import { gzip, gzipSync } from 'node:zlib';

export async function compressReport(report: string) {
  return gzipSync(report); // expect: node-sync-compression-in-async
}

export async function compressReportAsync(report: string) {
  return promisify(gzip)(report); // clean: node-sync-compression-in-async
}

export async function rendererVersion() {
  return execFileSync('renderer', ['--version'], { encoding: 'utf8' }); // expect: node-sync-process-in-async
}

export async function rendererVersionAsync() {
  const result = await promisify(execFile)('renderer', ['--version']); // clean: node-sync-process-in-async
  return result.stdout;
}

type ExportJob = { run(): Promise<void>; report(): void };

export async function exportAll(events: EventEmitter, jobs: ExportJob[]) {
  for (const job of jobs) {
    events.on('progress', job.report); // expect: node-event-listener-leak
    await job.run();
  }
}

export async function exportWithCleanup(events: EventEmitter, jobs: ExportJob[]) {
  for (const job of jobs) {
    events.on('progress', job.report); // clean: node-event-listener-leak
    try {
      await job.run();
    } finally {
      events.off('progress', job.report);
    }
  }
}
