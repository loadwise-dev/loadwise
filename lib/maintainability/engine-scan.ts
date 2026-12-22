import { restoreUndefinedKeys, runScanKind } from '../performance/engine/go-engine.js';
import { crossFileRules, partiallyCheckedRules } from '../shared/rules/maintainability/rule-ids.js';
import { listFiles } from '../shared/system/project-files.js';
import { analyzePolyglot, nonJsLanguages } from './polyglot.js';
import type { SkippedFile } from '../shared/types.js';
import type { MaintainabilityPolicy } from './types/policy.js';
import type { PreviewScan, ScanOptions, SourceScan } from './types/scan-report.js';

type EngineSourceScan = Omit<SourceScan, 'identifierIndex' | 'projectFiles'> & {
  identifierIndex?: [string, string][];
  identifierWitnesses?: [string, string[]][];
};

async function scanInGo(
  root: string,
  policy: MaintainabilityPolicy,
  options: ScanOptions & { workerLimit?: number; previewIdentifiers?: boolean },
  isAnalyzableSource: (file: string) => boolean,
  isOtherSource: (file: string) => boolean,
  changed?: ReadonlySet<string>,
): Promise<PreviewScan> {
  const { isIgnored, limitsFor, dataAccess, ...settings } = policy;
  const { inScope, indexIdentifiers } = options;
  const ignored = new Set<string>();
  const ignoredSubtrees = new Set<string>();
  const inventorySkips: SkippedFile[] = [];
  const coverage = { skippedLink: false, skippedFiles: inventorySkips };
  // Record decisions while selecting the polyglot inputs. Go scans this inventory
  // and uses these tables for the whole-project rules instead of listing again.
  const inventory = listFiles(
    root,
    policy.exclude,
    isIgnored &&
      ((file, subtree) => {
        if (!isIgnored(file, subtree)) return false;
        (subtree ? ignoredSubtrees : ignored).add(file);
        return true;
      }),
    undefined,
    coverage,
  );
  const reusable = !changed && !inScope && !policy.exclude.length && !isIgnored && !inventorySkips.length;
  // Both the index and the preview use this same inventory, which omits links.
  // An unreadable entry still disables reuse through inventorySkips.
  const previewIdentifiers = options.previewIdentifiers && indexIdentifiers && reusable;
  const targets = changed ? inventory.filter((file) => changed.has(file)) : inventory;
  const jsFiles = targets.filter(isAnalyzableSource);
  const polyglot = await analyzePolyglot({
    root,
    files: targets.filter(isOtherSource),
    ...(changed && { includeDuplicates: false }),
    parameterLimit: (file) => (limitsFor?.(file) ?? policy.limits).longParameterCount,
  });
  const { result, notes } = runScanKind<EngineSourceScan>('maint', {
    root,
    inventory,
    workerLimit: jsFiles.length >= (options.parallelFrom ?? Infinity) ? (options.workerLimit ?? 1) : 1,
    inventorySkips,
    inventorySkippedLink: coverage.skippedLink,
    languages: nonJsLanguages,
    changedFiles: changed && [...changed],
    polyglot,
    policy: {
      ...settings,
      dataAccess: dataAccess && { ...dataAccess, modules: [...dataAccess.modules] },
      limitsFor: limitsFor && Object.fromEntries(jsFiles.map((file) => [file, limitsFor(file)])),
      ignored: isIgnored && Object.fromEntries([...ignored].map((file) => [file, true])),
      ignoredSubtrees: isIgnored && Object.fromEntries([...ignoredSubtrees].map((file) => [file, true])),
    },
    options: {
      indexIdentifiers,
      ...(previewIdentifiers && { previewIdentifiers }),
      mayEnableRule:
        changed &&
        options.mayEnableRule &&
        Object.fromEntries(
          [...crossFileRules, ...partiallyCheckedRules].map((id) => [id, options.mayEnableRule?.(id)]),
        ),
      inScope: inScope && Object.fromEntries(inventory.map((file) => [file, inScope(file)])),
    },
  });
  for (const note of notes) console.error(note);
  for (const finding of result.findings) restoreUndefinedKeys(finding);
  const { identifierIndex, identifierWitnesses, ...scan } = result;
  // Private-method previews use the same sorted listing and skip links the same way.
  // Share the inventory Go scanned before filtering it by language or file type.
  const complete = reusable && !scan.skippedFiles?.length && !scan.skippedRules?.length && !scan.partialRules?.length;
  if (identifierIndex)
    return { ...scan, identifierIndex: new Map(identifierIndex), ...(complete && { projectFiles: inventory }) };
  if (previewIdentifiers && complete && identifierWitnesses)
    return { ...scan, identifierWitnesses: new Map(identifierWitnesses), projectFiles: inventory };
  return scan;
}

export { scanInGo };
