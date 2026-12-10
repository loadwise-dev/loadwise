// Scan for changed-lines mode: analyses only the changed files, while imports still resolve against
// the whole project. Once that many files changed, the full scan is faster (it runs on threads) and
// keeps every rule, so it runs instead. Cross-file rules that need every file are skipped:
// duplicate-implementation, and dependency cycles that pass through unchanged files. Folder
// boundaries and placement rules still run, since they only need the changed files' imports.
import { listFiles, createResolver } from './cli/inputs.js';
import { archivedCopies, sourceContext } from './analysis/snapshot-context.js';
import { checkGraph } from './architecture/architecture.js';
import { checkPlacement } from './architecture/layout.js';
import { checkTsconfigStrictness } from './quality/tsconfig-strict.js';
import { analyzePolyglot } from './polyglot.js';
import { readSources, analyzeSource } from './analysis/analyze-source.js';
import type { Finding, SkippedFile } from '../shared/types.js';
import { noteFlowSkips } from '../shared/reporting/flow-skips.js';
import { noteOnce } from '../shared/reporting/coverage-notes.js';
import type { ModuleEdge } from './types/module-graph.js';
import type { MaintainabilityPolicy } from './types/policy.js';
import type { ScanOptions, SourceScan } from './types/scan-report.js';
import {
  scan,
  isAnalyzableSource,
  isOtherSource,
  reportUnparsable,
  reportUnparsablePolyglot,
  sourceCoverage,
  PARALLEL_FROM_FILES,
} from './scan.js';

// Each needs every file's imports, exports or bodies, which this mode does not read.
const crossFileRules = ['duplicate-implementation', 'unreferenced-file', 'unused-dependency', 'unused-export'];
// Cycles through the changed files are still found; only those through unchanged files are missed.
const partiallyCheckedRules = ['dependency-cycle'];

// Rules the user turned off are left out, so the note and the report fields name only lost coverage.
function noteSkippedCrossFileRules(skippedRules: readonly string[], partialRules: readonly string[]): void {
  const missed = [
    skippedRules.length && `rules that need every file (${skippedRules.join(', ')})`,
    partialRules.length && 'dependency cycles that pass through unchanged files',
  ].filter(Boolean);
  if (!missed.length) return;
  noteOnce(
    'maintainability-changed-cross-file-rules',
    `Note: the changed-lines maintainability scan skipped ${missed.join(' and ')}. Run a full scan to include them.`,
  );
}

async function scanChangedFiles(
  root: string,
  policy: MaintainabilityPolicy,
  changedFiles: readonly string[],
  { parallelFrom = PARALLEL_FROM_FILES, inScope, mayEnableRule = () => true }: ScanOptions = {},
): Promise<SourceScan> {
  if (changedFiles.length >= parallelFrom) return scan(root, policy, { inScope });
  const coverage = { skippedLink: false };
  const inventory = listFiles(root, policy.exclude, policy.isIgnored, undefined, coverage);
  const sourceFiles = inventory.filter(isAnalyzableSource);
  const known = new Set(sourceFiles);
  const targets = changedFiles.filter((file) => known.has(file)).sort((a, b) => (a < b ? -1 : a > b ? 1 : 0));
  const changed = new Set(changedFiles);
  const polyglotTargets = inventory.filter((file) => changed.has(file) && isOtherSource(file));
  const resolve = createResolver(root, known);
  const texts = await readSources(root, targets);
  const findings: Finding[] = checkPlacement(inventory, policy.placement);
  const edges: ModuleEdge[] = [];
  const constEnums = new Map<string, string[]>();
  const generated = new Set<string>();
  const skippedFiles: SkippedFile[] = [];
  targets.forEach((file, index: number) => {
    const analysis = analyzeSource(root, file, texts[index], resolve, {
      ...policy,
      limits: policy.limitsFor?.(file) ?? policy.limits,
    });
    if (analysis.parseErrors !== undefined) return reportUnparsable(root, skippedFiles, file, analysis.parseErrors);
    if (analysis.generated) generated.add(file);
    for (const finding of analysis.findings) findings.push(finding);
    for (const edge of analysis.edges) edges.push(edge);
    constEnums.set(file, analysis.constEnums);
  });
  const polyglot = await analyzePolyglot({
    root,
    files: polyglotTargets,
    includeDuplicates: false,
    parameterLimit: (file) => (policy.limitsFor?.(file) ?? policy.limits).longParameterCount,
  });
  for (const finding of polyglot.findings) findings.push(finding);
  for (const finding of checkTsconfigStrictness(
    root,
    inventory.filter((file) => changed.has(file)),
  ))
    findings.push(finding);
  reportUnparsablePolyglot(root, skippedFiles, polyglot);
  noteFlowSkips(skippedFiles);
  // The full scan checks dependencies only over the whole unfiltered, fully parsed project without skipped links, so
  // only then is that coverage lost. Unparsable unchanged files are not read here, so they can still over-report.
  const dependenciesChecked =
    !coverage.skippedLink &&
    !inScope &&
    !policy.isIgnored &&
    !policy.exclude.length &&
    sourceFiles.length > 0 &&
    !skippedFiles.length;
  const skippedRules = crossFileRules.filter(
    (ruleId) => mayEnableRule(ruleId) && (ruleId !== 'unused-dependency' || dependenciesChecked),
  );
  // When every source file changed and parsed, the import graph is whole and cycles are fully checked.
  const wholeGraph = constEnums.size === sourceFiles.length;
  const partialRules = wholeGraph ? [] : partiallyCheckedRules.filter(mayEnableRule);
  noteSkippedCrossFileRules(skippedRules, partialRules);
  for (const finding of checkGraph({ files: sourceFiles, edges, boundaries: policy.boundaries, constEnums }))
    findings.push(finding);
  const snapshots = archivedCopies(inventory);
  for (const finding of findings) {
    const reason = finding.contextualReason || sourceContext(finding, snapshots, generated, root);
    if (reason) finding.contextualReason = reason;
  }
  return {
    mode: 'source',
    ...sourceCoverage({
      inventory,
      jsFiles: targets,
      otherSources: polyglotTargets,
      edges,
      placementRuleCount: policy.placement.length,
      inScope,
    }),
    findings,
    ...(skippedFiles.length && { skippedFiles }),
    ...(skippedRules.length && { skippedRules }),
    ...(partialRules.length && { partialRules }),
  };
}

export { scanChangedFiles };
