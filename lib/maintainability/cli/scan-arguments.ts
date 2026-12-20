import { parseArgs } from 'node:util';
import { extractBaselineFlags } from '../../shared/reporting/baseline-flags.js';

export function parseMaintainabilityArguments(args: readonly string[]) {
  const { args: checkerArgs, ...baselineOptions } = extractBaselineFlags(args);
  const parsed = parseArgs({
    args: checkerArgs,
    allowPositionals: true,
    options: {
      help: { type: 'boolean', short: 'h' },
      json: { type: 'boolean' },
      format: { type: 'string' },
      config: { type: 'string' },
      'loadwise-config': { type: 'string' },
      ignore: { type: 'string', multiple: true, default: [] },
      graph: { type: 'string' },
      engine: { type: 'string' },
      'include-contextual': { type: 'boolean' },
      'fail-on': { type: 'string' },
      'min-impact': { type: 'string' },
      staged: { type: 'boolean' },
      'changed-since': { type: 'string' },
      fix: { type: 'boolean' },
      yes: { type: 'boolean' },
      only: { type: 'string', multiple: true, default: [] },
      // Internal: `loadwise fix` scans with --json and applies the edits itself; `all` or the ids it will apply.
      'fix-selection': { type: 'string' },
      comments: { type: 'boolean' },
      'no-comments': { type: 'boolean' },
      'no-format': { type: 'boolean' },
      workspace: { type: 'string', multiple: true, default: [] },
    },
  });
  return { ...parsed, baselineOptions };
}
