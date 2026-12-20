import os from 'node:os';
import { MessageChannel, Worker, receiveMessageOnPort, type MessagePort } from 'node:worker_threads';

// Starting a thread costs more than a few hundred lookups.
const PARALLEL_FROM_DIRECTORIES = 512;
const MAXIMUM_THREADS = 8;
// Directories without a reply by then are left to the caller, which resolves them itself.
const WAIT_MILLISECONDS = 10_000;

/** `fs.realpathSync.native` of one directory: the path, or the code of the error it threw. */
export type NativeRealpath = { path: string } | { code: string | undefined };

// Inline source keeps the helper usable from the CLI and from bundles that place modules elsewhere.
const helperSource = `
const fs = require('node:fs');
const { workerData } = require('node:worker_threads');
const { directories, port, signal } = workerData;
const results = directories.map((directory) => {
  try {
    return { path: fs.realpathSync.native(directory) };
  } catch (error) {
    return { code: typeof error?.code === 'string' ? error.code : undefined };
  }
});
port.postMessage(results);
Atomics.add(signal, 0, 1);
Atomics.notify(signal, 0);
`;

/**
 * Resolves each directory with `fs.realpathSync.native` on helper threads and waits for them. Small batches,
 * and directories whose helper failed or did not answer in time, are left out of the map.
 */
export function nativeRealpaths(directories: readonly string[]): Map<string, NativeRealpath> {
  const results = new Map<string, NativeRealpath>();
  const threads = Math.min(MAXIMUM_THREADS, os.availableParallelism() - 1);
  if (directories.length < PARALLEL_FROM_DIRECTORIES || threads < 2) return results;
  const signal = new Int32Array(new SharedArrayBuffer(Int32Array.BYTES_PER_ELEMENT));
  const size = Math.ceil(directories.length / threads);
  const helpers: { worker: Worker; port: MessagePort; directories: readonly string[] }[] = [];
  try {
    for (let start = 0; start < directories.length; start += size) {
      const chunk = directories.slice(start, start + size);
      const { port1, port2 } = new MessageChannel();
      const worker = new Worker(helperSource, {
        eval: true,
        workerData: { directories: chunk, port: port2, signal },
        transferList: [port2],
        execArgv: [],
      });
      helpers.push({ worker, port: port1, directories: chunk });
    }
    const deadline = performance.now() + WAIT_MILLISECONDS;
    for (let done = Atomics.load(signal, 0); done < helpers.length; done = Atomics.load(signal, 0)) {
      // A helper that fails before replying never signals.
      const remaining = deadline - performance.now();
      if (remaining <= 0 || Atomics.wait(signal, 0, done, remaining) === 'timed-out') break;
    }
    for (const helper of helpers) {
      const reply: NativeRealpath[] | undefined = receiveMessageOnPort(helper.port)?.message;
      reply?.forEach((result, index) => results.set(helper.directories[index], result));
    }
  } finally {
    for (const helper of helpers) {
      helper.port.close();
      void helper.worker.terminate();
    }
  }
  return results;
}
