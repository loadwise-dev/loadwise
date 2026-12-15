import { registeredRuleIds } from './reporting/pillar-rules.js';
import fs from 'node:fs';
import { fixScopeGuard, type FixScopeGuard } from './fix/fix-scope.js';
import path from 'node:path';
import { parseArgs } from 'node:util';
import { scanForFixes } from './check.js';
import { pillars } from './reporting/pillars.js';
import { realTarget } from './system/real-target.js';
import type { Finding, FixChange } from './types.js';
import { needsFixReview } from './fix/fix-safety.js';
import type { FileUpdate, FixableFinding } from './types/fix-run.js';
import { ruleWhy, withoutWhyComment } from './fix/fix-presentation.js';
import { labelledLines, previewDiff } from './fix/fix-terminal.js';
import { groupByReason } from './reporting/reason-groups.js';
import { formatHandoff, fixInstructions } from './fix/fix-handoff.js';
import { attachRecipeFixes } from './fix/fix-recipes.js';
import { readReversalReceipt, recordBulk } from './fix/fix-history.js';
import { writeReviewHandoff } from './agent/review-delivery.js';
import { hunkRange, writeFixes } from './fix/fix-convergence.js';
import { applyInteractiveFixes, validateInteractive } from './fix/fix-interactive.js';
import { writeFixUpdates } from './fix/project-file-access.js';
import { stylePatchLine } from './system/terminal-style.js';
import { printTerminalLine, terminalSafe } from './system/terminal-safe.js';
import { optionArguments, quoteArgument } from './system/shell-argument.js';
import { relativePosix } from './system/posix-path.js';
import { fixUsage } from './fix/fix-usage.js';
import { printRunNotes } from './fix/fix-run-notes.js';
import { CliUsageError } from './system/sentry.js';

interface BulkFixOptions {
  reviewReservations?: readonly Finding[];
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
      interactive: { type: 'boolean' },
      'dry-run': { type: 'boolean' },
      rule: { type: 'string', multiple: true },
      id: { type: 'string', multiple: true },
      handoff: { type: 'boolean' },
      review: { type: 'boolean' },
      json: { type: 'boolean' },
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
      throw new Error(`Project directory "${value}" ${target ? 'is not a directory' : 'does not exist'}.`);
    }
    return false;
  });
  if (directoryOperands.length > 1) throw new Error('fix accepts at most one project directory.');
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
        throw new Error(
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
    throw new Error('Choose either --patch or --polyglot-preview.');
  if (values.patch && (applyAutomatic || values.json || values.handoff || values.review))
    throw new Error(
      '--patch is read-only and prints only a Git patch. Use it without --apply, --yes, --json, --handoff, or --review.',
    );
  if (values.patch && process.stdout.isTTY) throw new Error('For --patch, redirect stdout to a file or pipe.');
  if (values.handoff && (applyAutomatic || values.all || values.recipe !== undefined))
    throw new Error('--handoff is read-only. Use it separately from --apply, --yes, --all and --recipe.');
  if (values.handoff && values.json)
    throw new Error('--handoff prints Markdown. Use check --json for a read-only JSON report.');
  if (values.handoff && values.review) throw new Error('--review cannot be combined with --handoff.');
  if (values.handoff && (values.comments || values['no-comments'] || values['no-format']))
    throw new Error('--handoff cannot be combined with --comments, --no-comments or --no-format.');
}

function pythonPreviewHash(values: FixValues, ids: readonly string[] | undefined, applyAutomatic: boolean) {
  const sourceHash = values['polyglot-preview']?.toLowerCase();
  if (sourceHash === undefined) return;
  if (!/^[\da-f]{64}$/.test(sourceHash) || ids?.length !== 1 || !ids[0])
    throw new Error(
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
    throw new Error('--polyglot-preview is read-only. It cannot use an apply or review-recording mode.');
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
    throw new Error('--record-reversal requires an applied run with --apply, --all, or --id.');
  if (values.review && dryRun)
    throw new Error(
      '--review saves an applied fix report; add --apply, --all or --id, or use check --review for a read-only report.',
    );
  if (ids?.includes('')) throw new Error('--id must be a nonempty finding ID for each selection.');
  if (ids && values.handoff) throw new Error('--id cannot be combined with --handoff.');
  if (values.recipe !== undefined && (!values.all || !values.recipe.trim())) {
    throw new Error('--recipe needs --all and a recipe name or local filename.');
  }
  const target = fixTarget(values, positionals);
  if (polyglotPreview && target.selected && (target.selected.length !== 1 || target.selected[0] !== 'maint'))
    throw new Error('--polyglot-preview only supports the maintainability checker.');
  const rules = (values.rule ?? []).flatMap((entry) => entry.split(',').map((rule) => rule.trim()));
  if (rules.includes('')) throw new Error('--rule must be a nonempty rule ID for each selection.');
  if (rules.length) {
    const knownRules = registeredRuleIds();
    const unknown = rules.find((rule) => !knownRules.has(rule));
    if (unknown) throw new Error(`Unknown Loadwise rule "${unknown}" in --rule.`);
  }
  // Remove mode flags by token index so option values and operands after "--" stay verbatim.
  const modeIndexes = new Set(
    tokens
      .filter((token) => token.kind === 'option' && ['apply', 'yes', 'dry-run'].includes(token.name))
      .map((token) => token.index),
  );
  const applyArgs = [...(values.all || ids ? [] : ['--apply']), ...args.filter((_, index) => !modeIndexes.has(index))];
  return {
    ...target,
    applyCommand: ['npx', 'loadwise', 'fix', ...applyArgs.map(quoteArgument)].join(' '),
    ids: ids ? new Set(ids) : undefined,
    includeReview: Boolean(values.all || ids),
    interactive: Boolean(values.interactive),
    dryRun,
    recordReversal: Boolean(values['record-reversal']),
    rules: rules.length ? new Set(rules) : undefined,
    handoff: Boolean(values.handoff),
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

function location(finding: Finding): string {
  return `${finding.file}:${finding.line}  ${finding.checker}/${finding.ruleId}  #${finding.id}`;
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

function counted(count: number, noun: string, plural = noun + 's'): string {
  return `${count} ${count === 1 ? noun : plural}`;
}

function printExplanation(label: string, text: string | undefined, indent: string): void {
  if (!text) return;
  for (const line of labelledLines(label, text, indent)) printTerminalLine(line);
}

function printFixes(applied: readonly FixableFinding[]): void {
  for (const group of groupByReason(applied, (finding) => [finding.checker, finding.ruleId])) {
    const [first] = group;
    const multiple = group.length > 1;
    const title = multiple
      ? `${first.checker}/${first.ruleId}  (${counted(group.length, 'fix', 'fixes')})`
      : location(first);
    printTerminalLine('  ' + title);
    printExplanation('Why', ruleWhy(first.ruleId), '    ');
    for (const finding of group) {
      if (multiple) printTerminalLine(`    ${finding.file}:${finding.line}  #${finding.id}`);
      printExplanation('Note', finding.fix.note, multiple ? '      ' : '    ');
    }
  }
}

function printOutstanding(title: string, findings: readonly Finding[]): void {
  if (!findings.length) return;
  console.log(`\n${title} (${findings.length})`);
  for (const finding of findings) printTerminalLine('  ' + location(finding));
}

function classifyFixes(
  findings: Finding[],
  directory: string,
  {
    guard,
    reviewReservations = findings,
    selectedById,
  }: Pick<BulkFixOptions, 'guard' | 'reviewReservations' | 'selectedById'>,
) {
  const reviewedRanges = new Map<string, [number, number][]>();
  // Selecting an automatic edit does not approve a different, overlapping review edit.
  const selection = selectedById && reviewReservations !== findings ? new Set(findings) : undefined;
  const target = (change: FixChange) => {
    const file = realTarget(path.resolve(directory, change.file));
    return process.platform === 'win32' ? file.toLowerCase() : file;
  };
  for (const finding of reviewReservations) {
    if (!finding.fix || !needsFixReview(finding.fix)) continue;
    if (selection?.has(finding)) continue;
    for (const change of finding.fix.changes) {
      const file = target(change);
      const ranges = reviewedRanges.get(file) ?? [];
      reviewedRanges.set(file, ranges);
      ranges.push(hunkRange(change));
    }
  }
  const automatic: FixableFinding[] = [];
  const manual: Finding[] = [];
  const review: FixableFinding[] = [];
  function touchesReviewedLines(change: FixChange): boolean {
    if (!reviewedRanges.size) return false;
    const [first, last] = hunkRange(change);
    return reviewedRanges.get(target(change))?.some(([start, end]) => first <= end && start <= last) ?? false;
  }
  const outsideScope: { finding: Finding; reason: string }[] = [];
  for (const finding of findings) {
    if (!hasFix(finding)) manual.push(finding);
    else if (guard && !finding.fix.changes.every((change) => guard.allowsChange(change)))
      outsideScope.push({
        finding,
        reason:
          'The complete fix extends outside the selected workspace or changed lines, or the staged file has unstaged edits. Review the diff and rescan the selected scope.',
      });
    else if (needsFixReview(finding.fix)) review.push(finding);
    else if (!finding.fix.changes.some(touchesReviewedLines)) automatic.push(finding);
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
    reviewReservations = findings,
  }: BulkFixOptions = {},
) {
  const { automatic, manual, review, outsideScope } = classifyFixes(findings, directory, {
    guard,
    reviewReservations,
    selectedById,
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
    printFixes([finding]),
  );
}

async function attachRecipe(scanned: Finding[], recipe: string | undefined, directory: string): Promise<Finding[]> {
  if (recipe === 'verified-private-types') {
    const { attachVerifiedPrivateTypes } = await import('../maintainability/unused/verified-private-types.js');
    return await attachVerifiedPrivateTypes(scanned, directory);
  }
  if (recipe) return await attachRecipeFixes(scanned, path.resolve(recipe), directory);
  return scanned;
}

function withoutFixComment(finding: Finding): Finding {
  return finding.fix ? { ...finding, fix: withoutWhyComment(finding.fix, finding.ruleId) } : finding;
}

function printDryRunDiff(updates: readonly FileUpdate[], directory: string): void {
  const printPatch = (line: string) => console.log(stylePatchLine(terminalSafe(line)));
  for (const { file, before, after } of updates) {
    const rel = relativePosix(directory, file);
    printPatch(before === undefined ? '--- /dev/null' : `--- a/${rel}`);
    printPatch(`+++ b/${rel}`);
    for (const line of previewDiff(before ?? '', after)) printPatch(line);
  }
}

function printFixReport(
  result: FixRunResult,
  directory: string,
  instructions: string,
  { includeReview, dryRun }: { includeReview: boolean; dryRun: boolean },
  runNotes: { format: boolean; staged: boolean | undefined },
): void {
  const { applied, manual, review, refused, changedFiles, updates } = result;
  const editKind = dryRun ? 'proposed' : includeReview ? 'generated' : 'automatic';
  const summary = `${counted(applied.length, editKind + ' fix', editKind + ' fixes')} in ${counted(changedFiles, 'file')}`;
  console.log(`${dryRun ? 'Preview' : 'Applied'}: ${summary}.`);
  printFixes(applied);
  if (includeReview && review.length) {
    const reviewedIds = new Set(review.map((finding) => finding.id));
    const reviewCount = applied.filter((finding) => reviewedIds.has(finding.id)).length;
    if (reviewCount) console.log(`  Includes ${counted(reviewCount, 'review-marked fix', 'review-marked fixes')}.`);
  }
  if (dryRun && updates.length) {
    console.log('\nDiff');
    printDryRunDiff(updates, directory);
  }
  printOutstanding('Requires individual review', result.pendingReview);
  printOutstanding('Manual changes', manual);
  if (refused.length) {
    console.log(`\nRefused fixes (${refused.length})`);
    for (const { finding, reason } of refused) {
      printTerminalLine('  ' + location(finding));
      for (const line of labelledLines('Reason', reason, '    ')) printTerminalLine(line);
    }
  }
  if (!dryRun || changedFiles) console.log('\n' + terminalSafe(instructions));
  printRunNotes({ dryRun, changedFiles, reversalId: result.reversalId, ...runNotes });
}

async function prepareFixes(
  scanned: Finding[],
  { recipe, scope, comments, ids }: ReturnType<typeof fixOptions>,
): Promise<Finding[]> {
  const withRecipe = await attachRecipe(scanned, recipe, scope.directory);
  const findings = comments ? withRecipe : withRecipe.map(withoutFixComment);
  const missingFix = ids && findings.find((finding) => !finding.fix);
  if (missingFix) throw new Error(`Invalid --id: #${missingFix.id} has no generated fix.`);
  return findings;
}

async function reverseFix(parsed: ReturnType<typeof parseFixArgs>, runId: string): Promise<number> {
  const allowed = new Set(['reverse', 'dry-run', 'apply', 'json']);
  if (
    parsed.tokens.some((token) => token.kind === 'option' && !allowed.has(token.name)) ||
    parsed.positionals.length > 1
  )
    throw new Error('--reverse accepts only one project directory and the --dry-run, --apply, and --json options.');
  if (parsed.values.apply && parsed.values['dry-run'])
    throw new Error('Choose either --dry-run or --apply with --reverse.');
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
    patch,
    recordReversal,
    polyglotPreview,
    format,
    verifyTypes,
    scope,
    scopeArgs,
  } = options;
  const action = dryRun ? 'Previewing fixes' : interactive ? 'Reviewing fixes' : 'Applying fixes';
  const scannedAll = await scanForFixes(
    polyglotPreview ? ['maint'] : selected,
    scopeArgs,
    json || handoff || patch || polyglotPreview ? undefined : action,
    // Interactive approval happens after the scan. No sibling removals have been selected yet.
    interactive ? new Set<string>() : ids,
    rules,
  );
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
    console.log(terminalSafe(formatHandoff(scanned, selected, scopeArgs, rules)));
    return 0;
  }
  const findings = await prepareFixes(scanned, options);
  const bulkOptions: BulkFixOptions = {
    // Reserve unselected review edits even when --id approves the selected fixes.
    reviewReservations: ids || (rules && !includeReview) ? scannedAll : findings,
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
    ? await applyInteractive(findings, scope.directory, bulkOptions)
    : applyBulkFixes(findings, scope.directory, bulkOptions);
  return outputFixResult(args, options, findings, result);
}

async function outputFixResult(
  args: readonly string[],
  options: ReturnType<typeof fixOptions>,
  findings: Finding[],
  result: FixRunResult,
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
    : fixInstructions(findings.length, selected, manual.length, scopeArgs, rules);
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
    { includeReview: includeReview || interactive, dryRun },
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
