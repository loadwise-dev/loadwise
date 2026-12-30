import { registeredRuleIds } from './reporting/pillar-rules.js';
import { findingsOfNamedRules, holdDoubtfulFixes } from './fix/fix-hidden.js';
import { isRuleHiddenByDefault } from './review-first-rules.js';
import fs from 'node:fs';
import { fixScopeGuard, type FixScopeGuard } from './fix/fix-scope.js';
import path from 'node:path';
import { parseArgs } from 'node:util';
import { requireSafeTuiFixes, scanForFixes } from './fix/fix-scan.js';
import { pillars } from './reporting/pillars.js';
import { realTarget } from './system/real-target.js';
import type { Finding, FixChange } from './types.js';
import { needsFixReview } from './fix/fix-safety.js';
import type { FixableFinding } from './types/fix-run.js';
import { withoutComments } from './fix/fix-presentation.js';
import { formatHandoff, fixInstructions } from './fix/fix-handoff.js';
import { attachRecipeFixes } from './fix/fix-recipes.js';
import { readReversalReceipt, recordBulk } from './fix/fix-history.js';
import { writeReviewHandoff } from './agent/review-delivery.js';
import { hunkRange, writeFixes } from './fix/fix-convergence.js';
import { applyInteractiveFixes, validateInteractive } from './fix/fix-interactive.js';
import { writeFixUpdates } from './fix/project-file-access.js';
import { terminalSafe } from './system/terminal-safe.js';
import { optionArguments, quoteArgument } from './system/shell-argument.js';
import { fixUsage } from './fix/fix-usage.js';
import { location, printFixes, printFixReport } from './fix/fix-report.js';
import { CliUsageError } from './system/sentry.js';

interface BulkFixOptions {
  reviewReservations?: readonly Finding[];
  /** Findings whose edits wait for `--id`; they reserve no lines, so listing them changes no other fix. */
  held?: ReadonlySet<Finding>;
  markContext?: boolean;
  guard?: FixScopeGuard;
  requireAll?: boolean;
  includeReview?: boolean;
  selectedById?: boolean;
  format?: boolean;
  verifyTypes?: boolean;
  dryRun?: boolean;
  recordReversal?: boolean;
}

function hasFix(finding: Finding): finding is FixableFinding {
  return Boolean(finding.fix);
}

function parseFixArgs(args: string[]) {
  return parseArgs({
    args,
    allowPositionals: true,
    tokens: true,
    options: {
      help: { type: 'boolean', short: 'h' },
      config: { type: 'string' },
      workspace: { type: 'string', multiple: true, default: [] },
      staged: { type: 'boolean' },
      uncommitted: { type: 'boolean' },
      'changed-since': { type: 'string' },
      yes: { type: 'boolean' },
      apply: { type: 'boolean' },
      all: { type: 'boolean' },
      'unsafe-fixes': { type: 'boolean' },
      interactive: { type: 'boolean' },
      'dry-run': { type: 'boolean' },
      rule: { type: 'string', multiple: true },
      id: { type: 'string', multiple: true },
      handoff: { type: 'boolean' },
      review: { type: 'boolean' },
      json: { type: 'boolean' },
      'all-findings': { type: 'boolean' },
      'include-contextual': { type: 'boolean' },
      patch: { type: 'boolean' },
      'record-reversal': { type: 'boolean' },
      reverse: { type: 'string' },
      'polyglot-preview': { type: 'string' },
      only: { type: 'string', multiple: true },
      recipe: { type: 'string' },
      comments: { type: 'boolean' },
      'no-comments': { type: 'boolean' },
      'no-format': { type: 'boolean' },
      'no-verify-types': { type: 'boolean' },
    },
  });
}

type FixValues = ReturnType<typeof parseFixArgs>['values'];

function fixTarget(values: FixValues, positionals: readonly string[]) {
  const selected = new Set<string>();
  const checkerFor = (selector: string) =>
    pillars.find(({ name, jsonKey }) => selector === name || selector === jsonKey);
  const directoryOperands = positionals.filter((value) => {
    if (value.split(',').every((item) => checkerFor(item.trim()))) return false;
    const target = fs.statSync(value, { throwIfNoEntry: false });
    if (target?.isDirectory()) return true;
    if (target || path.isAbsolute(value) || value.includes('/') || value.includes(path.sep)) {
      throw new CliUsageError(`Project directory "${value}" ${target ? 'is not a directory' : 'does not exist'}.`);
    }
    return false;
  });
  if (directoryOperands.length > 1) throw new CliUsageError('fix accepts at most one project directory.');
  const directory = path.resolve(directoryOperands[0] ?? '.');
  const scopeArgs = [
    ...directoryOperands.map((operand) => (operand.startsWith('-') ? './' + operand : operand)),
    ...(values.config === undefined ? [] : optionArguments('--config', values.config)),
    ...values.workspace.flatMap((selector) => optionArguments('--workspace', selector)),
    ...(values.uncommitted ? ['--uncommitted'] : []),
    ...(values.staged ? ['--staged'] : []),
    ...(values['changed-since'] === undefined ? [] : optionArguments('--changed-since', values['changed-since'])),
  ];
  for (const list of [...(values.only ?? []), ...positionals.filter((value) => !directoryOperands.includes(value))]) {
    for (const item of list.split(',')) {
      const selector = item.trim();
      const checker = checkerFor(selector);
      if (!checker)
        throw new CliUsageError(
          `Invalid checker "${selector}". Choose performance, reliability, maintainability, security, or accessibility.`,
        );
      selected.add(checker.name);
    }
  }
  return {
    scopeArgs,
    scope: {
      directory,
      workspace: values.workspace,
      staged: values.staged,
      ref: values.uncommitted ? 'HEAD' : values['changed-since'],
    },
    selected: selected.size ? [...selected] : undefined,
  };
}

function validatePatchAndHandoff(values: FixValues, applyAutomatic: boolean): void {
  if (values['polyglot-preview'] !== undefined && values.patch)
    throw new CliUsageError('Choose either --patch or --polyglot-preview.');
  if (values.patch && (applyAutomatic || values.json || values.handoff || values.review))
    throw new CliUsageError(
      '--patch is read-only and prints only a Git patch. Use it without --apply, --yes, --json, --handoff, or --review.',
    );
  if (values.patch && process.stdout.isTTY) throw new CliUsageError('For --patch, redirect stdout to a file or pipe.');
  if (values.handoff && (applyAutomatic || values.all || values['unsafe-fixes'] || values.recipe !== undefined))
    throw new CliUsageError(
      '--handoff is read-only. Use it separately from --apply, --yes, --all, --unsafe-fixes and --recipe.',
    );
  if (values.handoff && values.json)
    throw new CliUsageError('--handoff prints Markdown. Use check --json for a read-only JSON report.');
  if (values.handoff && values.review) throw new CliUsageError('--review cannot be combined with --handoff.');
  if (values.handoff && (values.comments || values['no-comments'] || values['no-format']))
    throw new CliUsageError('--handoff cannot be combined with --comments, --no-comments or --no-format.');
}

function pythonPreviewHash(values: FixValues, ids: readonly string[] | undefined, applyAutomatic: boolean) {
  const sourceHash = values['polyglot-preview']?.toLowerCase();
  if (sourceHash === undefined) return;
  if (!/^[\da-f]{64}$/.test(sourceHash) || ids?.length !== 1 || !ids[0])
    throw new CliUsageError(
      '--polyglot-preview needs the saved SHA-256 source hash and one finding --id. Multiple edits may overlap.',
    );
  if (
    applyAutomatic ||
    values.all ||
    values.handoff ||
    values.review ||
    values['record-reversal'] ||
    values.recipe !== undefined
  )
    throw new CliUsageError('--polyglot-preview is read-only. It cannot use an apply or review-recording mode.');
  return sourceHash;
}

function fixOptions(args: string[], { values, positionals, tokens } = parseFixArgs(args)) {
  const applyAutomatic = Boolean(values.apply || values.yes);
  validatePatchAndHandoff(values, applyAutomatic);
  const ids = values.id?.flatMap((entry) => entry.split(',').map((id) => id.trim()));
  const polyglotPreview = pythonPreviewHash(values, ids, applyAutomatic);
  const dryRun = Boolean(
    values.patch ||
    polyglotPreview ||
    values['dry-run'] ||
    (!values.interactive && !applyAutomatic && !values.all && !ids && !values.handoff),
  );
  if (values['record-reversal'] && (dryRun || values.handoff))
    throw new CliUsageError('--record-reversal requires an applied run with --apply, --all, or --id.');
  if (values.review && dryRun)
    throw new CliUsageError(
      '--review saves an applied fix report; add --apply, --all or --id, or use check --review for a read-only report.',
    );
  if (ids?.includes('')) throw new CliUsageError('--id must be a nonempty finding ID for each selection.');
  if (ids && values.handoff) throw new CliUsageError('--id cannot be combined with --handoff.');
  if (values.recipe !== undefined && (!values.all || !values.recipe.trim())) {
    throw new CliUsageError('--recipe needs --all and a recipe name or local filename.');
  }
  const target = fixTarget(values, positionals);
  if (polyglotPreview && target.selected && (target.selected.length !== 1 || target.selected[0] !== 'maint'))
    throw new CliUsageError('--polyglot-preview only supports the maintainability checker.');
  const rules = (values.rule ?? []).flatMap((entry) => entry.split(',').map((rule) => rule.trim()));
  if (rules.includes('')) throw new CliUsageError('--rule must be a nonempty rule ID for each selection.');
  if (rules.length) {
    const knownRules = registeredRuleIds();
    const unknown = rules.find((rule) => !knownRules.has(rule));
    if (unknown) throw new CliUsageError(`Unknown Loadwise rule "${unknown}" in --rule.`);
  }
  // Remove mode flags by token index so option values and operands after "--" stay verbatim.
  const modeIndexes = new Set(
    tokens
      .filter((token) => token.kind === 'option' && ['apply', 'yes', 'dry-run'].includes(token.name))
      .map((token) => token.index),
  );
  // The launcher hands `--all-findings` on under its older name; the printed command uses the current one.
  const applyArgs = [
    ...(values.all || ids ? [] : ['--apply']),
    ...args.filter((_, index) => !modeIndexes.has(index)),
  ].map((argument) => (argument === '--include-contextual' ? '--all-findings' : argument));
  return {
    ...target,
    applyCommand: ['npx', 'loadwise', 'fix', ...applyArgs.map(quoteArgument)].join(' '),
    ids: ids ? new Set(ids) : undefined,
    includeReview: Boolean(values.all || values['unsafe-fixes'] || ids),
    interactive: Boolean(values.interactive),
    dryRun,
    recordReversal: Boolean(values['record-reversal']),
    rules: rules.length ? new Set(rules) : undefined,
    handoff: Boolean(values.handoff),
    allFindings: Boolean(values['all-findings'] || values['include-contextual']),
    requestReview: Boolean(values.review),
    json: Boolean(values.json),
    patch: Boolean(values.patch),
    polyglotPreview,
    recipe: values.recipe,
    comments: !values['no-comments'],
    format: !values['no-format'],
    verifyTypes: !values['no-verify-types'],
  };
}

function selectFindingIds(findings: Finding[], ids: Set<string> | undefined): Finding[] {
  if (!ids) return findings;
  const matches = findings.filter((finding) => finding.id && ids.has(finding.id));
  const byId = Map.groupBy(matches, (finding) => finding.id);
  for (const id of ids) {
    const count = byId.get(id)?.length ?? 0;
    if (!count)
      throw new Error(`Invalid --id: #${id} is absent from the selected scan. Run loadwise check to refresh the IDs.`);
    if (count > 1) throw new Error(`Invalid --id: #${id} is ambiguous. Narrow the scan with --only.`);
  }
  return matches;
}

function classifyFixes(
  findings: Finding[],
  directory: string,
  {
    guard,
    reviewReservations = findings,
    selectedById,
    held,
  }: Pick<BulkFixOptions, 'guard' | 'reviewReservations' | 'selectedById' | 'held'>,
) {
  const reviewedRanges = new Map<string, [number, number][]>();
  const explicitRanges = new Map<string, [number, number][]>();
  // Selecting an automatic edit does not approve a different, overlapping review edit.
  const selection = selectedById && reviewReservations !== findings ? new Set(findings) : undefined;
  const target = (change: FixChange) => {
    const file = realTarget(path.resolve(directory, change.file));
    return process.platform === 'win32' ? file.toLowerCase() : file;
  };
  for (const finding of reviewReservations) {
    if (!finding.fix || !needsFixReview(finding.fix) || held?.has(finding)) continue;
    if (selection?.has(finding)) continue;
    const reservations = finding.fix.requiresExplicitSelection ? explicitRanges : reviewedRanges;
    for (const change of finding.fix.changes) {
      const file = target(change);
      const ranges = reservations.get(file) ?? [];
      reservations.set(file, ranges);
      ranges.push(hunkRange(change));
    }
  }
  const automatic: FixableFinding[] = [];
  const manual: Finding[] = [];
  const review: FixableFinding[] = [];
  function touchesReservedLines(changes: readonly FixChange[], reservations: typeof reviewedRanges): boolean {
    if (!reservations.size) return false;
    return changes.some((change) => {
      const [first, last] = hunkRange(change);
      return reservations.get(target(change))?.some(([start, end]) => first <= end && start <= last);
    });
  }
  const outsideScope: { finding: Finding; reason: string }[] = [];
  for (const finding of findings) {
    if (!hasFix(finding)) {
      manual.push(finding);
      continue;
    }
    if (guard && !finding.fix.changes.every((change) => guard.allowsChange(change))) {
      outsideScope.push({
        finding,
        reason:
          'The complete fix extends outside the selected workspace or changed lines, or the staged file has unstaged edits. Review the diff and rescan the selected scope.',
      });
      continue;
    }
    const { changes, requiresExplicitSelection } = finding.fix;
    const overlapsExplicit = !requiresExplicitSelection && touchesReservedLines(changes, explicitRanges);
    // --all may approve ordinary review edits, but cannot consume an explicit edit through another finding.
    if (overlapsExplicit && !selectedById)
      review.push({ ...finding, fix: { ...finding.fix, requiresExplicitSelection: true } });
    else if (needsFixReview(finding.fix)) review.push(finding);
    else if (!overlapsExplicit && !touchesReservedLines(changes, reviewedRanges)) automatic.push(finding);
    else if (selection)
      outsideScope.push({
        finding,
        reason: 'An overlapping edit requires individual approval. Review the overlapping fixes and rescan.',
      });
    else review.push(finding);
  }
  return { automatic, manual, review, outsideScope };
}

function applyBulkFixes(
  findings: Finding[],
  directory: string,
  {
    includeReview = false,
    selectedById = false,
    format = false,
    verifyTypes = true,
    dryRun = false,
    requireAll = false,
    recordReversal = false,
    guard,
    held,
    reviewReservations = findings,
  }: BulkFixOptions = {},
) {
  const { automatic, manual, review, outsideScope } = classifyFixes(findings, directory, {
    guard,
    reviewReservations,
    selectedById,
    held,
  });
  if (requireAll && outsideScope.length)
    throw new CliUsageError(outsideScope.map(({ finding, reason }) => `#${finding.id}: ${reason}`).join('\n'));
  const canApplyReview = ({ fix }: FixableFinding) => includeReview && (selectedById || !fix.requiresExplicitSelection);
  const pendingReview = review.filter((finding) => !canApplyReview(finding));
  let reversalId: string | undefined;
  const written = writeFixes([...automatic, ...review.filter(canApplyReview)], directory, {
    requireAll,
    format,
    verifyTypes,
    dryRun,
    validateUpdates: guard?.validateUpdates,
    commitUpdates: recordReversal
      ? (applied, updates, beforeWrite) => {
          reversalId = recordBulk(directory, { applied, manual, pendingReview }, updates, (runId) => {
            const receipt = readReversalReceipt(directory, runId);
            const discardReceipt = () => receipt.discard();
            writeFixUpdates(updates, () => receipt.setState('applied'), beforeWrite, discardReceipt);
          });
          if (!reversalId) throw new Error('Could not save reversible fix history.');
        }
      : undefined,
  });
  return {
    automatic,
    manual,
    review,
    pendingReview,
    ...written,
    refused: [...outsideScope, ...written.refused],
    reversalId,
  };
}

type FixRunResult = ReturnType<typeof applyBulkFixes>;

function applyInteractive(findings: Finding[], directory: string, options: BulkFixOptions): Promise<FixRunResult> {
  return applyInteractiveFixes(classifyFixes(findings, directory, options), directory, options, (finding) =>
    printFixes([finding], options.markContext),
  );
}

async function attachRecipe(scanned: Finding[], recipe: string | undefined, directory: string): Promise<Finding[]> {
  if (recipe === 'verified-private-types') {
    const { attachVerifiedPrivateTypes } = await import('./fix/fix-private-types.js');
    return attachVerifiedPrivateTypes(scanned, directory);
  }
  if (recipe) return await attachRecipeFixes(scanned, path.resolve(recipe), directory);
  return scanned;
}

async function prepareFixes(
  scanned: Finding[],
  { recipe, scope, comments, ids }: ReturnType<typeof fixOptions>,
): Promise<Finding[]> {
  const findings = await attachRecipe(scanned, recipe, scope.directory);
  // Named approvals are matched to the scan by finding identity, even when removing comments.
  withoutComments(findings, comments);
  const missingFix = ids && findings.find((finding) => !finding.fix);
  if (missingFix) throw new Error(`Invalid --id: #${missingFix.id} has no generated fix.`);
  return findings;
}

/** The findings to fix, and whether lower-confidence ones are among them. */
async function scanFindings(options: ReturnType<typeof fixOptions>) {
  const { selected, dryRun, interactive, ids, rules, json, handoff, patch, polyglotPreview, scopeArgs, scope } =
    options;
  const action = dryRun ? 'Previewing fixes' : interactive ? 'Reviewing fixes' : 'Applying fixes';
  const scan = (contextual: boolean, repeated = false) =>
    scanForFixes({
      checkers: polyglotPreview ? ['maint'] : selected,
      scopeArgs: contextual ? [...scopeArgs, '--include-contextual'] : scopeArgs,
      action: json || handoff || patch || polyglotPreview ? undefined : action,
      // Interactive approval happens after the scan. No sibling removals have been selected yet.
      selectedIds: interactive ? new Set<string>() : ids,
      ruleIds: rules,
      repeated,
    });
  const namesHiddenRule = [...(rules ?? [])].some(isRuleHiddenByDefault);
  let contextual = options.allFindings || namesHiddenRule;
  let findings = await scan(contextual);
  // Naming an id is an explicit choice, so look among the hidden findings before calling it absent.
  if (!contextual && ids && [...ids].some((id) => !findings.some((finding) => finding.id === id))) {
    contextual = true;
    findings = await scan(contextual, true);
  }
  if (namesHiddenRule && !options.allFindings && !ids) findings = findingsOfNamedRules(findings, scope.directory);
  return { findings, contextual };
}

async function reverseFix(parsed: ReturnType<typeof parseFixArgs>, runId: string): Promise<number> {
  const allowed = new Set(['reverse', 'dry-run', 'apply', 'json']);
  if (
    parsed.tokens.some((token) => token.kind === 'option' && !allowed.has(token.name)) ||
    parsed.positionals.length > 1
  )
    throw new CliUsageError(
      '--reverse accepts only one project directory and the --dry-run, --apply, and --json options.',
    );
  if (parsed.values.apply && parsed.values['dry-run'])
    throw new CliUsageError('Choose either --dry-run or --apply with --reverse.');
  const { runReverse } = await import('./fix/fix-reverse.js');
  return runReverse({
    directory: path.resolve(parsed.positionals[0] ?? '.'),
    runId,
    apply: Boolean(parsed.values.apply),
    json: Boolean(parsed.values.json),
  });
}

async function runFix(args: string[]): Promise<number> {
  const parsed = parseFixArgs(args);
  if (parsed.values.help) {
    console.log(fixUsage);
    return 0;
  }
  if (parsed.values.interactive) validateInteractive(parsed.values);
  if (parsed.values.reverse !== undefined) return reverseFix(parsed, parsed.values.reverse);
  const options = fixOptions(args, parsed);
  const {
    selected,
    includeReview,
    interactive,
    dryRun,
    ids,
    rules,
    handoff,
    json,
    recordReversal,
    polyglotPreview,
    format,
    verifyTypes,
    scope,
    scopeArgs,
  } = options;
  const { findings: scannedAll, contextual: markContext } = await scanFindings(options);
  const scanned = selectFindingIds(rules ? scannedAll.filter((finding) => rules.has(finding.ruleId)) : scannedAll, ids);
  if (polyglotPreview) {
    const { previewPythonDebugger } = await import('./fix/fix-polyglot-preview.js');
    await previewPythonDebugger(scanned[0], {
      directory: scope.directory,
      sourceHash: polyglotPreview,
      guard: fixScopeGuard(scope),
      json,
    });
    return 0;
  }
  if (handoff) {
    console.log(terminalSafe(formatHandoff(scanned, selected, scopeArgs, rules, options.allFindings)));
    return 0;
  }
  const prepared = await prepareFixes(scanned, options);
  requireSafeTuiFixes(prepared, ids);
  // Named ids are explicit, so only a bulk selection holds doubtful findings back.
  const { findings, held } = holdDoubtfulFixes(prepared, scope.directory);
  const approved = ids ? prepared : findings;
  const reservations = ids || rules ? holdDoubtfulFixes(scannedAll, scope.directory) : undefined;
  const bulkOptions: BulkFixOptions = {
    // Reserve unselected review edits even when --id approves the selected fixes.
    reviewReservations: reservations?.findings ?? findings,
    held: reservations?.held ?? held,
    markContext,
    guard: fixScopeGuard(scope),
    requireAll: Boolean(ids) || recordReversal,
    selectedById: Boolean(ids),
    includeReview,
    format,
    verifyTypes,
    dryRun,
    recordReversal,
  };
  const result = interactive
    ? await applyInteractive(approved, scope.directory, bulkOptions)
    : applyBulkFixes(approved, scope.directory, bulkOptions);
  return outputFixResult(args, options, approved, result, markContext);
}

async function outputFixResult(
  args: readonly string[],
  options: ReturnType<typeof fixOptions>,
  findings: Finding[],
  result: FixRunResult,
  markContext: boolean,
): Promise<number> {
  const {
    selected,
    includeReview,
    interactive,
    dryRun,
    applyCommand,
    rules,
    json,
    patch,
    recordReversal,
    requestReview,
    scope,
    scopeArgs,
  } = options;
  const { applied, manual, pendingReview, refused, changedFiles, reversalId } = result;
  if (patch) {
    const { renderFixPatch } = await import('./fix/fix-patch.js');
    for (const { finding, reason } of refused) console.error(terminalSafe(location(finding) + ': ' + reason));
    process.stdout.write(renderFixPatch(result.updates, scope.directory));
    return 0;
  }
  if (changedFiles && !dryRun && !recordReversal)
    recordBulk(scope.directory, {
      applied,
      manual,
      pendingReview,
    });
  const instructions = dryRun
    ? changedFiles
      ? `To apply these fixes, run:\n${applyCommand}`
      : 'No proposed edits to apply.'
    : fixInstructions({
        findingCount: findings.length,
        selected,
        manualCount: manual.length,
        scopeArgs,
        rules,
        allFindings: options.allFindings,
      });
  const notApplied = refused.map(({ finding, reason }) => ({
    checker: finding.checker,
    id: finding.id,
    ruleId: finding.ruleId,
    ...(finding.file && { file: finding.file }),
    ...(finding.line !== undefined && { line: finding.line }),
    reason,
  }));
  const report = {
    changedFiles,
    dryRun,
    applied,
    manual,
    pendingReview,
    notApplied,
    instructions,
    ...(reversalId && { reversalId }),
  };
  if (requestReview && !dryRun)
    await writeReviewHandoff(scope.directory, 'fix', {
      args,
      format: 'json',
      report,
      exitCode: 0,
    });
  if (json) {
    console.log(JSON.stringify(report));
    return 0;
  }
  printFixReport(
    result,
    scope.directory,
    instructions,
    { includeReview: includeReview || interactive, dryRun, markContext },
    { format: options.format, staged: scope.staged },
  );
  if (reversalId)
    console.log(
      terminalSafe(
        `\nTo preview reversal, run:\nloadwise fix --reverse ${reversalId} ${quoteArgument(scope.directory)}`,
      ),
    );
  return 0;
}

export { runFix, applyBulkFixes, fixOptions, realTarget };
