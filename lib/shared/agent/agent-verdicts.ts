// `loadwise agent verdicts list | revoke | stats`: the saved false-positive and intentional decisions that keep
// findings out of later reports, made visible and reversible. `agent forget` is the same removal under its older name.
import { parseArgs } from 'node:util';
import { forgetReviewOutcomes } from '../fix/fix-history.js';
import { listVerdicts, verdictStats } from './remembered-verdicts.js';
import { formatSuggestions, savedFalsePositives, suggestModels } from './model-suggestions.js';
import { findProjectRoot } from '../fix/history-store.js';
import { terminalSafe } from '../system/terminal-safe.js';
import type { ListedVerdict, RuleVerdictStats } from './remembered-verdicts.js';

const usage =
  'Usage: loadwise agent verdicts list [--rule <rule-id>] [--json]\n' +
  '       loadwise agent verdicts revoke <finding-id> | --rule <rule-id>\n' +
  '       loadwise agent verdicts stats [--json]\n' +
  'Verdicts are saved by `loadwise agent verify --save`. Revoking one brings its finding back on the next scan.\n' +
  'Stats are computed from local review history only; nothing is sent anywhere.';

const percentDigits = 0;

function formatVerdicts(verdicts: readonly ListedVerdict[]): string {
  if (!verdicts.length) return 'No remembered verdicts.';
  const lines = verdicts.flatMap((verdict) => [
    `${verdict.id} ${verdict.ruleId} ${verdict.file}${verdict.line ? ':' + verdict.line : ''} (${verdict.status})`,
    '  ' + verdict.evidence,
  ]);
  const summary = `${verdicts.length} verdict(s). Revoke one with: loadwise agent verdicts revoke <id>`;
  // Saved evidence and file names come from reports and the project.
  return terminalSafe([...lines, summary].join('\n'));
}

function formatStats(stats: readonly RuleVerdictStats[]): string {
  if (!stats.length) return 'No reviewed findings in local history.';
  return stats
    .map(
      (rule) =>
        `${rule.ruleId}  n=${rule.reviewed}  false-positive ${(rule.falsePositiveRate * 100).toFixed(percentDigits)}%` +
        ` (${rule.falsePositive} fp, ${rule.intentional} intentional, ${rule.fixed} fixed, ${rule.verified} verified)`,
    )
    .join('\n');
}

function runList(args: string[]): number {
  const { values } = parseArgs({ args, options: { rule: { type: 'string' }, json: { type: 'boolean' } } });
  const verdicts = listVerdicts(process.cwd(), { rule: values.rule });
  console.log(values.json ? JSON.stringify({ verdicts }) : formatVerdicts(verdicts));
  return 0;
}

function runRevoke(args: string[]): number {
  const { values, positionals } = parseArgs({
    args,
    allowPositionals: true,
    options: { rule: { type: 'string' } },
  });
  const [id] = positionals;
  if (positionals.length > 1 || (id === undefined) === (values.rule === undefined)) throw new Error(usage);
  console.log(JSON.stringify({ revoked: forgetReviewOutcomes(process.cwd(), { rule: values.rule, id }) }));
  return 0;
}

function runStats(args: string[]): number {
  const { values } = parseArgs({ args, options: { json: { type: 'boolean' } } });
  const stats = verdictStats(process.cwd());
  const suggestions = suggestModels(savedFalsePositives(process.cwd()), findProjectRoot(process.cwd()));
  console.log(
    values.json
      ? JSON.stringify({ rules: stats, modelSuggestions: suggestions })
      : terminalSafe([formatStats(stats), ...formatSuggestions(suggestions)].join('\n')),
  );
  return 0;
}

function runAgentVerdicts(args: string[]): number {
  const [command, ...rest] = args;
  if (command === undefined || command === '--help' || command === '-h') {
    console.log(usage);
    return command === undefined ? 1 : 0;
  }
  if (rest.includes('--help') || rest.includes('-h')) {
    console.log(usage);
    return 0;
  }
  if (command === 'list') return runList(rest);
  if (command === 'revoke') return runRevoke(rest);
  if (command === 'stats') return runStats(rest);
  throw new Error(usage);
}

export { formatStats, formatVerdicts, runAgentVerdicts };
