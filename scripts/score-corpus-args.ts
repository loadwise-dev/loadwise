// Command-line parsing for score-corpus.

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
]);
const FLAG_NAMES_BOOLEAN = new Set(['scorecard', 'json', 'write-scores', 'allow-partial', 'per-pillar']);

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
  scorecard?: boolean;
  json?: boolean;
  'write-scores'?: boolean;
  'allow-partial'?: boolean;
  'per-pillar'?: boolean;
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
      options[name] = value;
    } else if (FLAG_NAMES_BOOLEAN.has(name)) {
      if (eqIndex !== -1) throw new Error(`Option --${name} does not take a value`);
      options[name] = true;
    } else {
      throw new Error(`Unknown option: --${name}`);
    }
  }
  return options;
}
