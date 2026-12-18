// Taint analysis stops at fixed depth and size limits rather than guessing. Each stop is counted per
// program so a scan can say once that findings through deeper or larger code may be missing.
import { AsyncLocalStorage } from 'node:async_hooks';
import type { Node } from 'typescript';
import type { ProgramAdapter } from '../../shared/types.js';

type TaintLimitKind = 'callDepth' | 'helperSize' | 'callSiteCap';

const limitMessages: Record<TaintLimitKind, (count: number) => string> = {
  callDepth: (count) => `stopped at the call-chain depth limit ${count} time${count === 1 ? '' : 's'}`,
  helperSize: (count) => `skipped ${count} helper function${count === 1 ? '' : 's'} too long to summarize`,
  callSiteCap: (count) => `capped the call sites examined for ${count} function${count === 1 ? '' : 's'}`,
};

function createLimits() {
  return {
    hitsByProgram: new WeakMap<ProgramAdapter, Record<TaintLimitKind, Set<Node>>>(),
    pendingTotals: { callDepth: 0, helperSize: 0, callSiteCap: 0 },
  };
}

const scanLimits = new AsyncLocalStorage<ReturnType<typeof createLimits>>();
// Direct createTaint callers can still request a note without entering a CLI scan.
const standaloneLimits = createLimits();
export function withTaintLimits<Result>(scan: () => Result): Result {
  return scanLimits.run(createLimits(), scan);
}

function hitsOf(program: ProgramAdapter): Record<TaintLimitKind, Set<Node>> {
  const { hitsByProgram } = scanLimits.getStore() ?? standaloneLimits;
  let hits = hitsByProgram.get(program);
  if (!hits)
    hitsByProgram.set(program, (hits = { callDepth: new Set(), helperSize: new Set(), callSiteCap: new Set() }));
  return hits;
}

function recordTaintLimit(program: ProgramAdapter, kind: TaintLimitKind, node: Node): void {
  const { pendingTotals } = scanLimits.getStore() ?? standaloneLimits;
  const nodes = hitsOf(program)[kind];
  if (nodes.has(node)) return;
  nodes.add(node);
  pendingTotals[kind]++;
}

const limitKinds: TaintLimitKind[] = ['callDepth', 'helperSize', 'callSiteCap'];

function noteFor(totals: Record<TaintLimitKind, number>): string | undefined {
  const reached = limitKinds.filter((kind) => totals[kind] > 0);
  if (reached.length === 0) return;
  const details = reached.map((kind) => limitMessages[kind](totals[kind])).join(', ');
  return `Note: taint analysis ${details}; findings through deeper call chains or larger helpers may be missing.`;
}

// The coverage note for every limit reached since the previous call (all programs of a workspace scan
// count), or undefined when none was; the counts start over afterwards.
function takeTaintLimitNote() {
  const { pendingTotals } = scanLimits.getStore() ?? standaloneLimits;
  const message = noteFor(pendingTotals);
  if (!message) return;
  const coverage = { status: 'incomplete' as const, ...pendingTotals };
  for (const kind of limitKinds) pendingTotals[kind] = 0;
  return { message, coverage };
}

// Limits a program scanned on a worker thread reached, counted as if this thread had scanned it.
function addTaintLimitTotals(totals: Readonly<Record<TaintLimitKind, number>>): void {
  const { pendingTotals } = scanLimits.getStore() ?? standaloneLimits;
  for (const kind of limitKinds) pendingTotals[kind] += totals[kind];
}

export { addTaintLimitTotals, recordTaintLimit, takeTaintLimitNote };
export type { TaintLimitKind };
