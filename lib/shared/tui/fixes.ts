import type { ParsedCheckOptions } from '../check-args.js';
import { isRecord } from '../system/is-record.js';
import { optionArguments } from '../system/shell-argument.js';
import { filterFindings, findingGroupKey, type TuiFinding, type TuiRow, type TuiState } from './state.js';

export function bulkSafeTargets(state: TuiState, current: TuiRow | undefined): TuiFinding[] {
  return filterFindings(state).filter((finding) => {
    if (finding.fixed || finding.fixSafety !== 'safe') return false;
    if (current?.kind !== 'group') return true;
    return current.key === findingGroupKey(state.mode, finding);
  });
}

// One scan per checker batch keeps edits to the same file on the same source snapshot.
// Bound the ID list to leave room for workspace paths on Windows command lines.
const maxIdsPerBatch = 512;

export function* fixBatches(targets: readonly TuiFinding[]) {
  for (const [checkerShort, findings] of Map.groupBy(targets, (finding) => finding.checkerShort)) {
    for (let start = 0; start < findings.length; start += maxIdsPerBatch) {
      const ids = findings.slice(start, start + maxIdsPerBatch).map((finding) => finding.id);
      yield { checkerShort, ids };
    }
  }
}

export function buildFixArgs(checkerShort: string, ids: readonly string[], { directory, values }: ParsedCheckOptions) {
  const scope = values.workspace.flatMap((selector) => optionArguments('--workspace', selector));
  if (values.staged) scope.push('--staged');
  else if (values.uncommitted) scope.push('--uncommitted');
  else if (values['changed-since'] !== undefined)
    scope.push(...optionArguments('--changed-since', values['changed-since']));

  // The unified writer validates every hunk against the selected Git and workspace scope.
  const args = scope.length
    ? ['fix', directory, '--only', checkerShort, '--id', ids.join(','), '--json']
    : [checkerShort, '-p', directory, '--fix', '--only', ids.join(','), '--json'];
  if (values.config !== undefined)
    args.push(...optionArguments(scope.length ? '--config' : '--loadwise-config', values.config));
  if (values['include-contextual']) args.push('--include-contextual');
  return [...args, ...scope];
}

// A checker can apply some IDs and fail others. The unified command reports
// finding objects, while standalone checkers also report bare IDs.
export function readFixResult(stdout: string, ids: readonly string[]) {
  let report: unknown;
  try {
    report = JSON.parse(stdout);
  } catch {
    return { fixed: new Set<string>() };
  }
  const fixed = new Set<string>();
  if (!isRecord(report) || report.dryRun) return { fixed };
  const requested = new Set(ids);
  for (const entries of [report.applied, report.alreadyApplied]) {
    if (!Array.isArray(entries)) continue;
    for (const entry of entries) {
      const id = isRecord(entry) ? entry.id : entry;
      if (typeof id === 'string' && requested.has(id)) fixed.add(id);
    }
  }
  const failures = report.failed ?? report.notApplied;
  const first = Array.isArray(failures) ? failures[0] : undefined;
  const reason = isRecord(first) && typeof first.reason === 'string' ? first.reason : undefined;
  return { fixed, reason };
}
