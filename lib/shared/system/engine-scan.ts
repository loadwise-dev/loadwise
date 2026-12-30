import { packageRoot } from '../package-root.js';
import { scanOnce, startEngineRun } from './engine-session.js';
import { engineBinary } from './go-binary.js';
import { parseEngineJson } from './parse-engine-json.js';

const protocolVersion = 4;

interface Reply<Result> {
  kind: string;
  version?: number;
  scan?: string;
  message?: string;
  result?: Result;
}

type ScanAnswer<Result> = { result: Result } | { error: string };

/** Run one scan from engine/internal/protocol. A session reuses the binary across repeated calls. */
export function requestEngineScan<Result>(
  kind: string,
  operation: string,
  payload: object,
  mode: 'once' | 'session',
): ScanAnswer<Result> {
  const binary = engineBinary();
  const input = JSON.stringify({
    version: protocolVersion,
    currentDirectory: process.cwd(),
    pillars: [],
    omitInputs: true,
    packageRoot,
    jobs: [],
    scans: [{ kind, payload }],
  });
  const run = mode === 'once' ? scanOnce(binary, input) : startEngineRun(binary, input).wait();
  if (run.error) throw new Error(`The Go engine did not start (${run.error.message}).`);
  const replies =
    run.status === 0
      ? run.stdout
          .split('\n')
          .filter(Boolean)
          .map((line) => parseEngineJson<Reply<Result>>(line, operation))
      : [];
  const answer = replies.find((reply) => reply.scan === kind);
  if (replies[0]?.version === protocolVersion) {
    if (answer?.kind === 'scan' && answer.result !== undefined) return { result: answer.result };
    if (answer?.kind === 'error' && answer.message) return { error: answer.message };
  }
  throw new Error(
    answer?.message ?? `The Go engine stopped early (exit ${run.status}): ${run.stderr.trim()} Rebuild the engine.`,
  );
}
