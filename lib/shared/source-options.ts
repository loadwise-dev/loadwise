import type { ParseArgsConfig } from 'node:util';
import { CliUsageError } from './system/sentry.js';
import { parseMinImpact } from './reporting/impact-levels.js';
import { resolveFormat } from './formats/index.js';
import type { BaselineFlagOptions } from './types/baseline.js';
import type { SourceCheckValues } from '../performance/types/source-check-values.js';

const sourceCheckOptions = {
  project: { type: 'string', short: 'p' },
  workspace: { type: 'string', multiple: true, default: [] },
  policy: { type: 'string' },
  'loadwise-config': { type: 'string' },
  'fail-on': { type: 'string', default: 'all' },
  'include-contextual': { type: 'boolean', default: false },
  json: { type: 'boolean' },
  format: { type: 'string' },
  watch: { type: 'boolean' },
  engine: { type: 'string' },
  ignore: { type: 'string', multiple: true, default: [] },
  'min-impact': { type: 'string' },
  schema: { type: 'string' },
  yes: { type: 'boolean' },
  only: { type: 'string', multiple: true, default: [] },
  comments: { type: 'boolean' },
  'no-comments': { type: 'boolean' },
  'no-format': { type: 'boolean' },
  staged: { type: 'boolean' },
  'changed-since': { type: 'string' },
  online: { type: 'boolean' },
} satisfies NonNullable<ParseArgsConfig['options']>;

/** Refuses the options of a source checker that a watch cannot take, in the engine's words. */
function validateWatchOptions(
  values: SourceCheckValues,
  positionals: readonly string[],
  baselineOptions: BaselineFlagOptions,
): void {
  if (values.project && positionals.length)
    throw new CliUsageError('Choose either a project or explicit source files.');
  if (!['all', 'contract'].includes(values['fail-on'])) throw new CliUsageError('--fail-on must be all or contract.');
  if (!['auto', 'go'].includes(values.engine ?? 'auto')) throw new CliUsageError('--engine must be auto or go.');
  if (positionals.length) throw new CliUsageError('--watch requires a project config.');
  if (values.only.length) throw new CliUsageError('--only is only valid with --fix.');
  if (baselineOptions.baseline || baselineOptions.writeBaseline)
    throw new CliUsageError('--baseline and --write-baseline cannot be combined with --fix or --watch.');
  if (values.yes) throw new CliUsageError('--yes is only valid with --fix.');
  if (values.comments || values['no-comments'] || values['no-format'])
    throw new CliUsageError('--comments, --no-comments and --no-format are only valid with --fix.');
  if (['sarif', 'github'].includes(resolveFormat(values)))
    throw new CliUsageError('--format sarif and github cannot be combined with --watch or --fix.');
  if (values.online) throw new CliUsageError('--online needs the security checker.');
  parseMinImpact(values['min-impact']);
}

export { sourceCheckOptions, validateWatchOptions };
