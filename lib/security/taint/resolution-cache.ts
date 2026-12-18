import type { Expression } from 'typescript';
import type { TaintResult, TaintState } from '../../shared/types.js';

interface ResolutionFrame {
  kind: 'pending' | 'clean' | 'invalid';
  depth: number;
  generation: number;
  blockers?: Set<ResolutionFrame>;
  // Set on a clean result computed from an unfinished or depth-limited return summary: the summary
  // state it holds for.
  summaryEpoch?: number;
}

const noBlockers: ReadonlySet<ResolutionFrame> = new Set();

function recordBlocker(frame: ResolutionFrame | undefined, blocker: ResolutionFrame): void {
  // A dependency at this frame's own depth is a cycle internal to its resolution.
  if (frame && blocker.depth < frame.depth) (frame.blockers ??= new Set()).add(blocker);
}

function activeBlockers(frame: ResolutionFrame): ReadonlySet<ResolutionFrame> | undefined {
  const recorded = frame.blockers;
  if (!recorded) return noBlockers;
  let active: Set<ResolutionFrame> | undefined;
  for (const blocker of recorded) {
    if (blocker.kind === 'pending') continue;
    if (blocker.kind === 'invalid') return;
    // A clean completion can still depend on an older frame that has yet to finish.
    const inherited = activeBlockers(blocker);
    if (!inherited) return;
    active ??= new Set(recorded);
    active.delete(blocker);
    for (const dependency of inherited) active.add(dependency);
  }
  return (frame.blockers = active ?? recorded);
}

type ResolveExpression = (expression: Expression, state: TaintState) => TaintResult | undefined;

// `incompleteEvents` counts results computed from an unfinished return summary; a clean result seen
// while it moved may only be an artifact of that placeholder, so it is not stored. `summaryDepth` is
// the return summary nesting depth: a result found with more depth left must not answer a deeper
// lookup. `summaryEpoch` changes whenever a summary lookup could answer differently.
interface SummaryState {
  incompleteEvents(): number;
  summaryDepth(): number;
  summaryEpoch(): number;
}

const noSummaries: SummaryState = { incompleteEvents: () => 0, summaryDepth: () => 0, summaryEpoch: () => 0 };

function createResolutionCache(evaluate: ResolveExpression, summaries: SummaryState = noSummaries): ResolveExpression {
  const { incompleteEvents, summaryDepth, summaryEpoch } = summaries;
  const results = new Map<Expression, Map<string, { value: TaintResult | undefined }>>();
  const traversal = new Map<Expression, Map<string, ResolutionFrame>>();
  let current: ResolutionFrame | undefined;
  let generation = 0;
  // Reusing a result that leaned on an unfinished summary makes the reader lean on it too.
  let provisionalReuses = 0;
  const incompleteReads = () => incompleteEvents() + provisionalReuses;
  const objectIds = new WeakMap<object, number>();
  let nextObjectId = 1;
  function objectId(value: object | undefined): string {
    if (!value) return '';
    let id = objectIds.get(value);
    if (id === undefined) {
      id = nextObjectId++;
      objectIds.set(value, id);
    }
    return String(id);
  }
  // Every pinned call in the chain, since an outer one still decides its function's parameters.
  function callChainId(pinned: TaintState['defaultCall']): string {
    const ids: string[] = [];
    for (let link = pinned; link; link = link.outer) ids.push(objectId(link.call));
    return ids.join(',');
  }

  function reuseMiss(cached: ResolutionFrame): boolean {
    if (cached.kind === 'pending') {
      recordBlocker(current, cached);
      return true;
    }
    if (cached.kind !== 'clean' || cached.generation !== generation) return false;
    const provisional = cached.summaryEpoch !== undefined;
    // Under another summary state the same lookup could find a value this one missed.
    if (provisional && cached.summaryEpoch !== summaryEpoch()) return false;
    const blockers = activeBlockers(cached);
    if (!blockers) return false;
    for (const blocker of blockers) recordBlocker(current, blocker);
    if (provisional) provisionalReuses++;
    return true;
  }

  // A clean result computed from an unfinished summary is never settled. Within the lookup it is kept
  // for the summary state it was computed under, since recomputing it there walks the same path to
  // the same miss; dropping it instead re-walks every path to it, which is exponential in their depth.
  function keepProvisional(
    frame: ResolutionFrame,
    epochBefore: number,
    byKey: Map<string, ResolutionFrame>,
    key: string,
  ) {
    if (summaryEpoch() === epochBefore) frame.summaryEpoch = epochBefore;
    else byKey.delete(key);
  }

  return (expression, state) => {
    const key = [
      state.sinkKind,
      state.hops,
      objectId(state.summary?.fn),
      state.summary?.index,
      callChainId(state.defaultCall),
      objectId(state.instance?.creation),
      objectId(state.closure),
      objectId(state.parameterModel),
      summaryDepth(),
    ].join(':');
    const result = results.get(expression)?.get(key);
    if (result) return result.value;
    let byKey = traversal.get(expression);
    if (!byKey) traversal.set(expression, (byKey = new Map()));
    const cached = byKey.get(key);
    if (cached && reuseMiss(cached)) return;

    const outer = current;
    const frame: ResolutionFrame = { kind: 'pending', depth: (outer?.depth ?? -1) + 1, generation };
    current = frame;
    byKey.set(key, frame);
    const incompleteBefore = incompleteReads();
    const epochBefore = summaryEpoch();
    try {
      const value = evaluate(expression, state);
      const blockers = frame.blockers;
      const incomplete = incompleteReads() !== incompleteBefore;
      if (value) generation++;
      if (value || (!blockers && !incomplete)) {
        let settled = results.get(expression);
        if (!settled) results.set(expression, (settled = new Map()));
        settled.set(key, { value });
      }
      // A value discovered during this evaluation may change a path that stopped at a cycle.
      frame.kind = frame.generation === generation ? 'clean' : 'invalid';
      if (!value && incomplete) keepProvisional(frame, epochBefore, byKey, key);
      if (blockers) for (const blocker of blockers) recordBlocker(outer, blocker);
      return value;
    } catch (error) {
      frame.kind = 'invalid';
      byKey.delete(key);
      throw error;
    } finally {
      current = outer;
      // A cycle miss is provisional, so its dependency frames live only for this lookup.
      if (!outer) traversal.clear();
    }
  };
}

export { createResolutionCache };
