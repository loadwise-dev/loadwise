import type { ParseArgsConfig } from 'node:util';
import { CliUsageError } from '../../shared/system/sentry.js';
import { parseMinImpact } from '../../shared/reporting/impact-levels.js';
import { resolveFormat } from '../../shared/formats/index.js';
import type { BaselineFlagOptions } from '../../shared/types/baseline.js';
import type { SourceCheckValues } from '../types/source-check-values.js';
import type { SourceCommand } from '../types/source-command.js';
import { selectGoEngine } from '../engine/go-engine.js';

type BaselineSelection = BaselineFlagOptions;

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
  native: { type: 'boolean' },
  engine: { type: 'string' },
  ignore: { type: 'string', multiple: true, default: [] },
  'min-impact': { type: 'string' },
  schema: { type: 'string' },
  fix: { type: 'boolean' },
  yes: { type: 'boolean' },
  only: { type: 'string', multiple: true, default: [] },
  comments: { type: 'boolean' },
  'no-comments': { type: 'boolean' },
  'no-format': { type: 'boolean' },
  staged: { type: 'boolean' },
  'changed-since': { type: 'string' },
  // Internal: `loadwise check` passes `--with rel,sec,a11y` to run several checkers over one Program.
  with: { type: 'string' },
  // Internal: a default `loadwise check` leaves the rules whose findings it would hide unrun (skipped-rules.ts).
  'skip-hidden-rules': { type: 'boolean' },
  online: { type: 'boolean' },
} satisfies NonNullable<ParseArgsConfig['options']>;

function sourceEngine(values: SourceCheckValues, positionals: readonly string[]): string {
  if (values.native && (values.engine ?? 'native') !== 'native')
    throw new CliUsageError('--native is an alias for --engine native.');
  const engine = values.native ? 'native' : (values.engine ?? 'auto');
  if (!['auto', 'native', 'js', 'go'].includes(engine))
    throw new CliUsageError('--engine must be auto, native, js or go.');
  if (values.watch && engine === 'native')
    throw new CliUsageError('--native supports one-shot checks. Use --watch with the incremental JS compiler.');
  if (values.watch && engine === 'go')
    throw new CliUsageError('--engine go supports one-shot checks. Use --watch with the incremental JS compiler.');
  if (values.watch && positionals.length) throw new CliUsageError('--watch requires a project config.');
  return engine;
}

function selectedFixIds(values: SourceCheckValues, baselineOptions: BaselineSelection): string[] {
  const onlyIds = values.only
    .flatMap((list) => list.split(','))
    .map((id) => id.trim())
    .filter(Boolean);
  if (values.only.length && !values.fix) throw new CliUsageError('--only is only valid with --fix.');
  if (values.only.length && !onlyIds.length) throw new CliUsageError('--only needs at least one finding id.');
  if (values.fix && values.watch) throw new CliUsageError('--fix cannot be combined with --watch.');
  if ((baselineOptions.baseline || baselineOptions.writeBaseline) && (values.fix || values.watch)) {
    throw new CliUsageError('--baseline and --write-baseline cannot be combined with --fix or --watch.');
  }
  if (baselineOptions.writeBaseline && (values.staged || values['changed-since'] !== undefined)) {
    throw new CliUsageError(
      '--write-baseline records every finding; it cannot be combined with --staged or --changed-since.',
    );
  }
  if (values.fix && resolveFormat(values) === 'json' && !onlyIds.length)
    throw new CliUsageError('--fix prints a report with --json only with --only.');
  if (values.yes && !values.fix) throw new CliUsageError('--yes is only valid with --fix.');
  if ((values.comments || values['no-comments'] || values['no-format']) && !values.fix)
    throw new CliUsageError('--comments, --no-comments and --no-format are only valid with --fix.');
  if (['sarif', 'github'].includes(resolveFormat(values)) && (values.fix || values.watch)) {
    throw new CliUsageError('--format sarif and github cannot be combined with --watch or --fix.');
  }
  return onlyIds;
}

const sharedCommands: readonly SourceCommand[] = ['perf', 'rel', 'sec', 'a11y'];

// The other checkers `--with` names, each once and never the running one.
function withCommands(values: Pick<SourceCheckValues, 'with'>, own: SourceCommand): SourceCommand[] {
  if (values.with === undefined) return [];
  const names = values.with.split(',').map((name) => name.trim());
  const others = sharedCommands.filter((command) => command !== own);
  const chosen = others.filter((command) => names.includes(command));
  if (names.some((name) => !others.some((command) => command === name)) || chosen.length !== names.length)
    throw new CliUsageError(`--with accepts ${others.join(', ')}.`);
  return chosen;
}

function validateSourceOptions(
  values: SourceCheckValues,
  positionals: readonly string[],
  baselineOptions: BaselineSelection,
  own: SourceCommand = 'perf',
): { engine: string; onlyIds: string[]; withCommands: SourceCommand[] } {
  if (values.project && positionals.length)
    throw new CliUsageError('Choose either a project or explicit source files.');
  if (!['all', 'contract'].includes(values['fail-on'])) throw new CliUsageError('--fail-on must be all or contract.');
  const engine = sourceEngine(values, positionals);
  const onlyIds = selectedFixIds(values, baselineOptions);
  const shared = withCommands(values, own);
  if (values.online && !shared.includes('sec')) throw new CliUsageError('--online needs the security checker.');
  if (shared.length && (values.watch || values.fix || engine === 'native'))
    throw new CliUsageError('--with cannot be combined with --watch, --fix or the native engine.');
  parseMinImpact(values['min-impact']);
  // Go uses the JS planner. Only explicit choices override the engine inherited from the parent checker.
  if (values.native || values.engine !== undefined) selectGoEngine(engine === 'go');
  return { engine: engine === 'go' ? 'js' : engine, onlyIds, withCommands: shared };
}

export { sourceCheckOptions, validateSourceOptions };
