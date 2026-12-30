// Command-line parsing for score-corpus.
import { SCOPED_REFUSAL } from './score-corpus-scope.js';

const FLAG_NAMES_WITH_VALUE = new Set([
  'from',
  'loadwise',
  'corpus',
  'repos',
  'rules',
  'concurrency',
  'heavy-concurrency',
  'min-precision',
  'save-reports',
  'sample',
  'compare-scope',
  'holdout-purpose',
]);
const FLAG_NAMES_BOOLEAN = new Set([
  'holdout',
  'scorecard',
  'json',
  'write-scores',
  'reviewed-legacy-baseline',
  'reviewed-corpus-change',
  'allow-partial',
  'per-pillar',
  'strict',
  'labelled-scope',
]);

/**
 * The command-line flags: a flag without a value is `true`, a flag that takes one holds its text.
 */
export interface ScoreOptions {
  [flag: string]: string | boolean | undefined;
  from?: string;
  loadwise?: string;
  corpus?: string;
  repos?: string;
  rules?: string;
  concurrency?: string;
  'heavy-concurrency'?: string;
  'min-precision'?: string;
  'save-reports'?: string;
  sample?: string;
  'compare-scope'?: string;
  'holdout-purpose'?: string;
  strict?: boolean;
  holdout?: boolean;
  scorecard?: boolean;
  json?: boolean;
  'write-scores'?: boolean;
  'reviewed-legacy-baseline'?: boolean;
  'reviewed-corpus-change'?: boolean;
  'allow-partial'?: boolean;
  'per-pillar'?: boolean;
  'labelled-scope'?: boolean;
}

export function parseArgs(argv: readonly string[]): ScoreOptions {
  const options: ScoreOptions = {};
  for (let index = 0; index < argv.length; index++) {
    const raw = argv[index];
    if (!raw.startsWith('--')) throw new Error(`Unexpected argument: ${raw}`);
    const body = raw.slice(2);
    const eqIndex = body.indexOf('=');
    const name = eqIndex === -1 ? body : body.slice(0, eqIndex);
    if (FLAG_NAMES_WITH_VALUE.has(name)) {
      const value = eqIndex === -1 ? argv[++index] : body.slice(eqIndex + 1);
      if (value === undefined || value === '' || (eqIndex === -1 && value.startsWith('--'))) {
        throw new Error(`Missing value for --${name}`);
      }
      if (name === 'concurrency' || name === 'heavy-concurrency') {
        const count = Number(value);
        if (!Number.isSafeInteger(count) || count <= 0) throw new Error(`--${name} must be a positive integer.`);
      }
      options[name] = value;
    } else if (FLAG_NAMES_BOOLEAN.has(name)) {
      if (eqIndex !== -1) throw new Error(`Option --${name} does not take a value`);
      options[name] = true;
    } else {
      throw new Error(`Unknown option: --${name}`);
    }
  }
  if (options['labelled-scope'] && (options.strict || options['write-scores'] || options.scorecard))
    throw new Error(SCOPED_REFUSAL);
  if (
    options.sample !== undefined &&
    (!options.json || !Number.isSafeInteger(Number(options.sample)) || Number(options.sample) < 1)
  )
    throw new Error('--sample requires a positive integer and --json.');
  if (options.holdout && (options.scorecard || options.strict || options['write-scores']))
    throw new Error('--holdout is for independent measurements only. It cannot check or update the baseline.');
  if (options.holdout && !options.from && !options.corpus?.trim())
    throw new Error('--holdout requires --corpus <holdout-checkouts> or --from <saved-reports>.');
  if (options['holdout-purpose'] !== undefined && !options.holdout)
    throw new Error('--holdout-purpose only applies to --holdout runs.');
  if (options.from && options['save-reports']) throw new Error('Choose --from or --save-reports.');
  if (options['reviewed-legacy-baseline'] && !options['write-scores'])
    throw new Error('--reviewed-legacy-baseline requires --write-scores.');
  if (options['reviewed-corpus-change'] && !options['write-scores'])
    throw new Error('--reviewed-corpus-change requires --write-scores; see bench/corpus/README.md.');
  if (options['write-scores'] && !options.from)
    throw new Error(
      'Save a candidate with --save-reports first, then review and promote with --from <directory> --write-scores.',
    );
  if (options.scorecard && Object.keys(options).length > 1)
    throw new Error('--scorecard is a separate rendering step.');
  if (options['labelled-scope'] && (options.from || options['compare-scope']))
    throw new Error('--labelled-scope selects what to scan. A replay reads the scope recorded with the reports.');
  if (options['compare-scope'] && !options.from)
    throw new Error('--compare-scope requires --from <scoped reports> and compares them with the full reports.');
  if (
    options['compare-scope'] &&
    (options.strict ||
      options['write-scores'] ||
      options.holdout ||
      options['min-precision'] ||
      options.sample ||
      options['allow-partial'])
  )
    throw new Error('--compare-scope is a replay comparison only.');
  return options;
}
