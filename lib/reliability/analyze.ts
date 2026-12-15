// The reliability rules that run as their own analyzer in the shared source pass. The reliability rules that grew up
// inside the performance analyzer still run there; the pass labels every finding by its rule's registered pillar.
import { checkSwallowedErrors } from './swallowed-errors.js';
import { checkInsertTerminators } from './sql-insert-terminator.js';
import { checkSuspiciousLogic } from './suspicious-logic.js';
import { checkBoundaryAccess } from './boundary-access.js';
import { checkJsonCasts } from './json-cast.js';
import { withSharedWalk } from './walk.js';
import { checkResourceLeaks } from './resource-leaks.js';
import { checkSameFileStreams } from './same-file-io.js';
import { checkDiscardedWriteCounts } from './short-write.js';
import { checkTestCleanupAfterAwait } from './test-cleanup-after-await.js';
import { checkChildProcesses } from './child-process.js';
import { checkErrorValues } from './error-values.js';
import { checkReactBugs } from './react-bugs.js';
import { checkSwitchExhaustive } from './switch-exhaustive.js';
import { checkPoolTimeout } from './pool-timeout.js';
import { checkUncaughtException } from './uncaught-exception.js';
import { checkParseFailureReset } from './parse-failure-reset.js';
import { checkLossyTextRewrite } from './lossy-text-rewrite.js';
import { checkCrlfLineSplit } from './crlf-line-split.js';
import { checkPromiseUsage } from './promise-usage.js';
import { checkDefaultNumericSorts } from './default-numeric-sort.js';
import { checkClientEnvUnavailable } from './client-env-unavailable.js';
import { ts } from '../shared/analysis/compiler.js';
import { reviewFixesRequested } from '../shared/fix/review-fix-mode.js';
import { isVendoredMinified } from '../shared/analysis/execution-context.js';
import { normalizeSlashes, relativePosix } from '../shared/system/posix-path.js';
import { relativeToProject, reviewedReason, reviewMarkers } from '../performance/analysis/review-context.js';
import type { SourceFile } from 'typescript';
import type { Finding, ProgramAdapter } from '../shared/types.js';
import type { PerformancePolicy } from '../performance/types/performance-policy.js';

const errorOptionsCache = new WeakMap<ProgramAdapter, boolean>();

function isModernDefaultLibrary(filename: string): boolean {
  const edition = /(?:^|[/\\])lib\.es(\d{4}|next)\.full\.d\.ts$/i.exec(filename)?.[1];
  return edition?.toLowerCase() === 'next' || Number(edition) >= 2022;
}

function supportsErrorOptions(program: ProgramAdapter, sourceFile: SourceFile): boolean {
  const cached = errorOptionsCache.get(program);
  if (cached !== undefined) return cached;
  const options = program.getCompilerOptions();
  const target = options.target ?? (options.configFilePath ? sourceFile.languageVersion : undefined);
  const nativeFiles = program.getSourceFileNames?.();
  // The native AST has no languageVersion. Its automatically selected full library identifies the default target.
  const modernTarget =
    target !== undefined
      ? target >= ts.ScriptTarget.ES2022
      : Boolean(options.configFilePath && !options.lib && nativeFiles?.some(isModernDefaultLibrary));
  const isErrorOptionsLibrary = (filename: string) => /(?:^|[/\\])lib\.es2022\.error\.d\.ts$/i.test(filename);
  const supported =
    modernTarget &&
    (nativeFiles?.some(isErrorOptionsLibrary) ??
      program.getSourceFiles?.().some(({ fileName }) => isErrorOptionsLibrary(fileName)) ??
      false);
  errorOptionsCache.set(program, supported);
  return supported;
}

function analyzeFile(program: ProgramAdapter, sourceFile: SourceFile, policy?: PerformancePolicy): Finding[] {
  if (sourceFile.isDeclarationFile || isVendoredMinified(sourceFile.fileName)) return [];
  // The rules recognise test and vendored folders by the path inside the project, not above it.
  const file = normalizeSlashes(relativeToProject(sourceFile.fileName));
  const checker = program.getTypeChecker();
  const compilerOptions = program.getCompilerOptions();
  const policyFile = policy?.projectDirectory ? relativePosix(policy.projectDirectory, sourceFile.fileName) : file;
  const poolBudget = policy?.ruleOptions?.('pool-without-connection-timeout', policyFile)?.connectionTimeoutMillis;
  const strictNullChecks = Boolean(compilerOptions.strictNullChecks ?? compilerOptions.strict);
  const findings = withSharedWalk(sourceFile, () => [
    ...checkSwallowedErrors(sourceFile, file, undefined, checker),
    ...checkInsertTerminators(sourceFile, file),
    ...checkSuspiciousLogic(sourceFile, file, compilerOptions, checker),
    ...checkBoundaryAccess(sourceFile, file, checker),
    ...checkJsonCasts(sourceFile, file, checker),
    ...checkResourceLeaks(sourceFile, file, checker),
    ...checkSameFileStreams(sourceFile, file, checker),
    ...checkDiscardedWriteCounts(sourceFile, file, checker, strictNullChecks),
    ...checkTestCleanupAfterAwait(sourceFile, file, checker),
    ...checkChildProcesses(sourceFile, file, checker),
    ...checkErrorValues(
      sourceFile,
      file,
      checker,
      supportsErrorOptions(program, sourceFile),
      reviewFixesRequested() ? program : undefined,
    ),
    ...checkReactBugs(sourceFile, file, checker, program.getCompilerOptions().jsxImportSource),
    ...checkSwitchExhaustive(sourceFile, file, checker),
    ...checkPoolTimeout(sourceFile, file, checker, poolBudget),
    ...checkUncaughtException(sourceFile, file, checker),
    ...checkParseFailureReset(sourceFile, file, checker),
    ...checkLossyTextRewrite(sourceFile, file, checker),
    ...checkCrlfLineSplit(sourceFile, file, checker),
    ...checkPromiseUsage(sourceFile, file, checker, strictNullChecks),
    ...checkDefaultNumericSorts(sourceFile, file, checker),
    ...checkClientEnvUnavailable(sourceFile, file, checker),
  ]);
  const hasReviewComments = reviewMarkers.some((marker) => sourceFile.text.includes(marker));
  return findings.map((finding) => {
    const reason = hasReviewComments ? reviewedReason(sourceFile, (finding.line ?? 1) - 1, finding.ruleId) : undefined;
    return { ...finding, file: sourceFile.fileName, ...(reason && { contextualReason: reason }) };
  });
}

export { analyzeFile };
