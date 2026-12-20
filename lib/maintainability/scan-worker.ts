import { parentPort, workerData } from 'node:worker_threads';
import { createResolver } from './cli/inputs.js';
import { readSourceFiles, analyzeSource } from './analysis/analyze-source.js';
import { errorMessage } from '../shared/system/error-code.js';
import type { SourceAnalysis } from './types/source-analysis.js';
import type { MissingBaseNote } from './types/module-resolver.js';
import type { BatchReply, BatchRequest, ScanWorkerData } from './types/scan-worker.js';

const { root, jsFiles, analysisOptions }: ScanWorkerData = workerData;
if (!parentPort) throw new Error('scan-worker must run as a worker thread.');
const port = parentPort;
const missingBases: MissingBaseNote[] = [];
const resolve = createResolver(root, jsFiles, [], (note) => missingBases.push(note));

function sendReply(reply: BatchReply): void {
  if (missingBases.length) reply.missingBases = missingBases.splice(0);
  port.postMessage(reply);
}

// Each request is a batch of project-relative files; the reply keeps their order. A failure is
// reported per file so the caller can raise the first one in file order, as a single-threaded scan
// would.
// A rejection in an async listener would crash the worker without a reply, so any failure outside
// the per-file analysis is reported for every file of the batch instead.
port.on('message', async ({ batch, files, limits, cachedFacts }: BatchRequest) => {
  try {
    const entries = await readSourceFiles(root, files);
    const results = files.map((file, index): SourceAnalysis => {
      try {
        return analyzeSource(root, file, entries[index].text, resolve, {
          ...analysisOptions,
          limits: limits?.[index] ?? analysisOptions.limits,
          disk: entries[index],
          cachedFacts: cachedFacts?.[index],
        });
      } catch (error) {
        return { failure: errorMessage(error) };
      }
    });
    sendReply({ batch, results });
  } catch (error) {
    sendReply({
      batch,
      results: files.map((): SourceAnalysis => ({ failure: errorMessage(error) })),
    });
  }
});
