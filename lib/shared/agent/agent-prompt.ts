// `loadwise agent prompt`: prints a concise, tool-agnostic prompt you can paste into any AI coding tool
// (Claude Code, Grok Build (formerly Cursor), Codex, Copilot, Devin (formerly Windsurf), Gemini CLI, etc.) to get
// high-signal Loadwise reviews.
import { parseArgs } from 'node:util';
import { optionArguments, quoteArgument } from '../system/shell-argument.js';

interface AgentPromptOptions {
  pr?: boolean;
  changedSince?: string;
  checkers?: string;
  reportFp?: boolean;
}

const promptUsage = 'Usage: loadwise agent prompt [--pr] [--changed-since git-ref] [--checkers perf,rel] [--report-fp]';
const checkersRe = /^[a-z0-9]+(,[a-z0-9]+)*$/i;
const changedSinceRe = /^[\w./~^@{}+-]+$/;

/** Builds the copy-pasteable AI review prompt grounded in Loadwise's highest-signal workflow. */
function buildAgentPrompt(options: AgentPromptOptions = {}): string {
  const checkers = (options.checkers ?? 'perf,rel').trim() || 'perf,rel';
  if (!checkersRe.test(checkers)) throw new Error(promptUsage);
  const changedSince = options.changedSince ?? (options.pr ? 'origin/main' : undefined);
  if (changedSince !== undefined && !changedSinceRe.test(changedSince)) throw new Error(promptUsage);
  const selection = [
    `--only ${checkers}`,
    ...(changedSince ? optionArguments('--changed-since', changedSince).map(quoteArgument) : []),
  ].join(' ');
  const scanCmd = `npx loadwise check ${selection} --min-impact high --json`;
  const previewCmd = `npx loadwise fix ${selection} --id FINDING_ID --dry-run`;

  const lines = [
    'Review this repository with Loadwise using the following workflow:',
    '',
    '1. Run a read-only JSON scan first (do not edit files yet; if you do not have shell access, ask the user to run this command and paste the output):',
    `   ${scanCmd}`,
    '   If database migrations changed, also run: npx loadwise rel migrations --json',
    '   Check stderr for any skipped checks (for example, missing node_modules or type definitions).',
    '',
    '2. Prioritize high-signal runtime bugs that tsc and ESLint miss:',
    '   - Transaction & pool leaks: pg-transaction-on-pool, prisma-transaction-client-escape, typeorm-transaction-client-escape',
    '   - Database & N+1 work: prisma-query-in-loop, orm-query-in-loop, index-missing-filter, index-missing-foreign-key',
    '   - Quadratic lookups & async resilience: array-repeated-find, http-call-without-timeout, floating-promise',
    '',
    '3. Verify every finding against callers, ordering, duplicate-key semantics, and tests before editing:',
    '   - For check-only requests, report recommended fixes vs. false positives and wait for the user to choose before editing.',
    `   - For an authorized fix, replace FINDING_ID with a verified ID from the scan and preview it with \`${previewCmd}\`.`,
    '   - Check each hunk against the original scope. Remove `--dry-run` only after approval for the selected finding. Keep any directory, config, workspace and Git filters. Leave the index untouched.',
    '   - Applying a fix rescans the project and can format the edits. The preview shows the generated changes before formatting. If approval covers only the exact previewed text, stop before applying.',
    '   - Skip bulk application. Edits marked `requiresExplicitSelection` need individual approval even with `--all`. Write a manual change only within the authorized scope.',
    '   - Use judgment on context-sensitive rules: leave intentional small-object merges (`reduce-copy-accumulator` on 2-4 keys), intentional per-row JSON formatting (`json-stringify-in-loop`), and static/build-time `Promise.all` (`unbounded-promise-all`) alone unless they are on a real hot path.',
    '',
    '4. Verify after any edit:',
    '   - Compare the actual diff with the preview and confirm every change stays within the approved scope.',
    '   - Run the project tests and typecheck, then re-run the same scoped Loadwise scan to confirm the targeted findings cleared with no regressions.',
  ];

  if (options.reportFp) {
    lines.push(
      '',
      '5. Optional false-positive reporting (opt-in only, privacy-safe):',
      '   - If you hit a clear false positive worth reporting upstream, ask the user for confirmation first.',
      '   - Only if approved, generate an anonymized GitHub issue link (never include proprietary code, file paths, or project names):',
      '     npx loadwise report-fp --rule <rule-id> --note "<generic pattern description>"',
    );
  }

  return lines.join('\n');
}

function runAgentPrompt(args: readonly string[]): number {
  const { values, positionals } = parseArgs({
    args,
    allowPositionals: true,
    options: {
      help: { type: 'boolean', short: 'h' },
      pr: { type: 'boolean' },
      'changed-since': { type: 'string' },
      checkers: { type: 'string' },
      'report-fp': { type: 'boolean' },
    },
  });
  if (values.help) {
    console.log(promptUsage);
    return 0;
  }
  if (positionals.length > 0) throw new Error(promptUsage);
  console.log(
    buildAgentPrompt({
      pr: values.pr,
      changedSince: values['changed-since'],
      checkers: values.checkers,
      reportFp: values['report-fp'],
    }),
  );
  return 0;
}

export { runAgentPrompt };
