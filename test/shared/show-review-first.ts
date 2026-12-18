import { isRuleHiddenByDefault, reviewFirstRules } from '../../lib/shared/review-first-rules.js';

// Detection and coverage tests scan fixtures with rules that are hidden by default (see
// lib/shared/review-first-rules.ts): every performance, reliability and security rule that evidence has not
// admitted. They add --include-contextual so they still assert what is detected.
const sourceCommands = new Set(['check', 'perf', 'rel', 'sec']);
// Subcommands of the checkers that take no --include-contextual option or read no source findings.
const informationFlags = new Set(['--help', '-h', '--version', '-v']);
const otherSubcommands = new Set(['traces', 'plan', 'db', 'migrations', 'help']);

export function showReviewFirst(args: readonly string[]): string[] {
  const positional = args.filter((argument) => !argument.startsWith('-'));
  const [command, subcommand] = positional;
  // A bare `loadwise --json` is a unified check.
  const takesFlag =
    (args.length === 0 || args[0].startsWith('-') || sourceCommands.has(command ?? '')) &&
    !otherSubcommands.has(subcommand ?? '') &&
    !args.some((argument) => informationFlags.has(argument)) &&
    !args.includes('--include-contextual');
  return takesFlag ? [...args, '--include-contextual'] : [...args];
}

// Review-first rules stay hidden under showUnprovenRules, so fixtures name them.
const reviewFirstRuleIds = [...reviewFirstRules].filter(isRuleHiddenByDefault);

// Fixtures whose exit code or `loadwise fix` run depends on rules hidden by default opt in through the config:
// `showUnprovenRules` shows unproven rules at their normal level, which --include-contextual does not (it lists
// them, but contextual findings never affect the exit code).
export function withReviewFirstOptIn(files: Readonly<Record<string, string>>): Record<string, string> {
  const configName = 'loadwise.config.json';
  const config = configName in files ? JSON.parse(files[configName]) : {};
  const rules = Object.fromEntries(reviewFirstRuleIds.map((ruleId) => [ruleId, 'error']));
  return {
    ...files,
    [configName]: JSON.stringify({ showUnprovenRules: true, ...config, rules: { ...rules, ...config.rules } }),
  };
}

export const reviewFirstOptInConfig = withReviewFirstOptIn({})['loadwise.config.json'];

// CLI tests whose exit codes predate the strict default run their children with every unproven rule shown at its
// normal level, as `"showUnprovenRules": true` would, without adding a config that changes config discovery.
export function showUnprovenRulesInChildren(): void {
  process.env.LOADWISE_SHOW_UNPROVEN_RULES = '1';
}
