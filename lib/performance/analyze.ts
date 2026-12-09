import path from 'node:path';
import { ts } from './engine/compiler.js';
import { withPrismaPackageInventory } from './schema/prisma-owners.js';
import { withSeoFileInventory } from './frontend/seo/package-inventory.js';
import { check as checkServiceLoops } from './query-loops/service-loops.js';
import { checkAwsClient, check as checkHttpTimeouts } from './request/http-timeouts.js';
import { check as checkHttpClientTimeouts } from './request/http-client-timeouts.js';
import { check as checkLiteralAwaits } from './async/literal-awaits.js';
import { check as checkTypeormUpdates } from './orm/typeorm-updates.js';
import { check as checkQueueLoops } from './query-loops/queue-loops.js';
import { check as checkUploadLimits } from './request/upload-limits.js';
import { check as checkPrismaAggregates } from './orm/prisma-aggregates.js';
import { check as checkTransactionIo } from './query-loops/transaction-io.js';
import { check as checkPureJsHashing } from './request/pure-js-hashing.js';
import { check as checkPageCounts } from './orm/page-counts.js';
import { check as checkTypeormUnusedCount } from './orm/typeorm-unused-count.js';
import { check as checkOrmUnusedCount } from './orm/orm-unused-count.js';
import { check as checkRedisKeys } from './datastores/redis-keys.js';
import { check as checkGuardQueries } from './query-loops/guard-queries.js';
import { check as checkAwaitBeforeEarlyExit } from './async/await-before-early-exit.js';
import { check as checkFindThenCreate } from './orm/find-then-create.js';
import { check as checkUnboundedListQueries } from './orm/unbounded-list-queries.js';
import { checkAssignment as checkCacheAssignment, check as checkMemoryGrowth } from './collections/memory-growth.js';
import { check as checkListOverfetch } from './collections/list-overfetch.js';
import { check as checkPrismaWideProjection } from './orm/prisma-wide-projection.js';
import { check as checkOffsetPagination } from './orm/offset-pagination.js';
import { check as checkPostgresJsPaging } from './orm/postgres-js-paging.js';
import { check as checkListCounts } from './collections/list-counts.js';
import { check as checkNotificationLoops } from './query-loops/notification-loops.js';
import { check as checkSessionStore } from './datastores/session-store.js';
import { check as checkCartesianIncludes } from './orm/cartesian-includes.js';
import { check as checkJoinedGraphs } from './orm/cartesian-joined-graphs.js';
import { check as checkRetryBackoff } from './async/retry-backoff.js';
import { check as checkJsonClone } from './collections/json-clone.js';
import { check as checkAsyncErrors } from './async/async-errors.js';
import { check as checkMongoosePatterns } from './orm/mongoose-patterns.js';
import { check as checkRequestHeavyWork } from './request/request-heavy-work.js';
import { check as checkBackendMastery, checkFileRouteWebhooks } from './request/backend-mastery.js';
import { checkLibraryTransactionEscape } from './query-loops/library-transaction-escape.js';
import {
  check as checkUnfilteredWrites,
  checkTemplate as checkUnfilteredWriteTemplate,
} from './orm/unfiltered-writes.js';
import { checkParallelReads as runParallelReads } from './query-loops/parallel-reads.js';
import { checkPrismaCall, checkPrismaRawTemplate } from './orm/prisma.js';
import { checkPostgresCall } from './datastores/postgres.js';
import { checkPostgresJsTemplate } from './datastores/postgres-js.js';
import { checkRowReads } from './orm/row-materialization.js';
import { checkRedisCall } from './datastores/redis.js';
import { checkPasswordHashing } from './request/password-hashing.js';
import { checkPgIntegrity } from './datastores/pg-integrity.js';
import { checkPrismaIntegrity } from './orm/prisma-integrity.js';
import { checkDependentWrites } from './query-loops/dependent-writes.js';
import { checkDrizzleCall } from './orm/drizzle.js';
import { checkWritePreflight } from './orm/drizzle-write-preflight.js';
import { checkOrmQuery, checkOrmTaggedQuery } from './orm/orm-queries.js';
import { createTransactionLoopCheck } from './orm/typeorm-transaction-loops.js';
import { checkPromiseAwait } from './async/awaits.js';
import { checkSortExtreme } from './collections/sort-extreme.js';
import { checkRebuiltRegExp, fixedRegExpRuleId } from './collections/regex-allocation.js';
import { checkNextPageFetches } from './frontend/next-fetch-waterfall.js';
import { checkSeoFile } from './frontend/seo/seo-rules.js';
import { checkNodeBlockingCall, flushBlockingCalls } from './request/node-fs.js';
import { checkPoolCreation } from './datastores/pooling.js';
import { check as checkLlmMaxTokens } from './request/llm-max-tokens.js';
import { checkLangChainModel } from './request/llm-sdk-calls.js';
import { checkCollectionCall, checkCollectionAssignment } from './collections/collections.js';
import { isRepeated } from './collections/repeated.js';
import { isTestSource, reviewedReason, reviewMarkers, repeatedReviewContext } from './analysis/review-context.js';
import { checkIndexUsage } from './index-rules/index-rules.js';
import { isLoopRule, loopImpact } from './cli/impact.js';
import { currentSnapshot } from './schema/context.js';
import { createPackageTypeChecker } from './analysis/package-types.js';
import { checkDiscardedErrorResult } from './async/discarded-error-result.js';
import { check as checkFloatingPromise } from './async/floating-promises.js';
import { checkPromiseReturnEscapesCatch } from './async/promise-return-escapes-catch.js';
import { checkReturnInFinally } from './async/return-in-finally.js';
import { checkReturnNewline } from './async/return-newline.js';
import { checkFrontendFile, checkFrontendNode } from './frontend/frontend-perf.js';
import { checkPhase5PerfNode, collectPhase5PerfFindings, phase5CliReason } from './request/phase5-rules.js';
import { checkLastInsertId } from './orm/last-insert-id.js';
import { check as checkPoolLastInsertId } from './orm/pool-last-insert-id.js';
import { check as checkMongodbUncastId } from './orm/mongodb-uncast-id.js';
import { check as checkInstanceLoadThenSave } from './orm/instance-load-then-save.js';
import { checkWorkbookDecodes } from './collections/workbook-decodes.js';
import { isVendoredMinified } from '../shared/analysis/execution-context.js';
import { hotPathOf } from '../shared/analysis/hot-path-graph.js';
import type { CallExpression, Node, SourceFile } from 'typescript';
import type { PerformancePolicy } from './types/performance-policy.js';
import type { Finding, PerformanceRuleContext, ProgramAdapter, ReportDetails } from '../shared/types.js';

/** A rule that inspects one call expression and reports through the shared context. */
type CallRule = (call: CallExpression, context: PerformanceRuleContext) => void;

function checkUnhandledResult(call: CallExpression, context: PerformanceRuleContext): void {
  if (!checkDiscardedErrorResult(call, context)) checkFloatingPromise(call, context);
}

import { check as checkStreamErrors } from './async/stream-errors.js';
import { normalizeSlashes, relativePosix } from '../shared/system/posix-path.js';

// Rules that each inspect one call expression and report through the shared context.
const callRules: CallRule[] = [
  checkServiceLoops,
  checkHttpTimeouts,
  checkHttpClientTimeouts,
  checkLiteralAwaits,
  checkTypeormUpdates,
  checkQueueLoops,
  checkUploadLimits,
  checkPrismaAggregates,
  checkTransactionIo,
  checkPureJsHashing,
  checkPageCounts,
  checkTypeormUnusedCount,
  checkOrmUnusedCount,
  checkRedisKeys,
  checkGuardQueries,
  checkAwaitBeforeEarlyExit,
  checkUnhandledResult,
  checkFindThenCreate,
  checkUnboundedListQueries,
  checkMemoryGrowth,
  checkListOverfetch,
  checkPrismaWideProjection,
  checkOffsetPagination,
  checkListCounts,
  checkNotificationLoops,
  checkLlmMaxTokens,
  checkSessionStore,
  checkCartesianIncludes,
  checkJoinedGraphs,
  checkRetryBackoff,
  checkJsonClone,
  checkAsyncErrors,
  checkStreamErrors,
  checkMongoosePatterns,
  checkMongodbUncastId,
  checkPoolLastInsertId,
  checkInstanceLoadThenSave,
  checkRequestHeavyWork,
  checkBackendMastery,
  checkRowReads,
  checkLibraryTransactionEscape,
  checkUnfilteredWrites,
];

const drizzlePrograms = new WeakMap<ProgramAdapter, boolean>();
const drizzleImport = /['"]drizzle-orm(?:\/[^'"]*)?['"]/;

function includesDrizzle(program: ProgramAdapter): boolean {
  if (!program.getSourceFiles) return true;
  const known = drizzlePrograms.get(program);
  if (known !== undefined) return known;
  // The rule accepts signatures declared inside this package, or, when its types are not installed,
  // a project import of it (the model fallback in drizzle.cjs then decides). Cache per compiler
  // snapshot.
  const included = program
    .getSourceFiles()
    .some(
      (source) =>
        normalizeSlashes(source.fileName).includes('/node_modules/drizzle-orm/') ||
        (!source.isDeclarationFile && drizzleImport.test(source.text)),
    );
  drizzlePrograms.set(program, included);
  return included;
}

function analyzeFile(
  program: ProgramAdapter,
  sourceFile: SourceFile,
  policy?: PerformancePolicy,
  forEachSourceCandidate = program.forEachSourceCandidate,
): Finding[] {
  return withPrismaPackageInventory(() =>
    withSeoFileInventory(() => scanFile(program, sourceFile, policy, forEachSourceCandidate)),
  );
}

function scanFile(
  program: ProgramAdapter,
  sourceFile: SourceFile,
  policy: PerformancePolicy | undefined,
  forEachSourceCandidate: ProgramAdapter['forEachSourceCandidate'],
): Finding[] {
  if (isVendoredMinified(sourceFile.fileName)) return [];
  const checker = program.getTypeChecker();
  const findings: Finding[] = [];
  const checkRegExp = policy?.performanceRuleEnabled?.(fixedRegExpRuleId, sourceFile.fileName) !== false;
  const checkDrizzle = includesDrizzle(program);
  const hasLastInsertId = checkDrizzle && /last_insert_id/i.test(sourceFile.text);
  const pendingBlockingCalls: CallExpression[] | undefined = checker.getSymbolsAtLocations ? [] : undefined;
  const checkTransactionLoop = createTransactionLoopCheck(sourceFile, checker);
  const snapshot = currentSnapshot();
  const compilerOptions = program.getCompilerOptions();
  const repeatedCache = new WeakMap<Node, boolean>();
  let hasReviewComments: boolean | undefined;
  const relativeFile = policy?.projectDirectory
    ? normalizeSlashes(path.relative(policy.projectDirectory, sourceFile.fileName))
    : normalizeSlashes(sourceFile.fileName);
  const context: PerformanceRuleContext = {
    checker,
    program,
    strictNullChecks: Boolean(compilerOptions?.strictNullChecks ?? compilerOptions?.strict),
    verbatimModuleSyntax: Boolean(compilerOptions?.verbatimModuleSyntax),
    fireAndForgetNames: new Set(policy?.fireAndForget),
    ruleOptions: (ruleId: string) => policy?.ruleOptions?.(ruleId, relativeFile),
    isRuleEnabled: (ruleId: string) => policy?.performanceRuleEnabled?.(ruleId, sourceFile.fileName) !== false,
    isRepeated(node: Node) {
      let repeated = repeatedCache.get(node);
      if (repeated === undefined) {
        repeated = isRepeated(node, checker);
        repeatedCache.set(node, repeated);
      }
      return repeated;
    },
    isPackageType: createPackageTypeChecker(checker),
    ruleOption(ruleId: string, option: string) {
      if (!policy?.ruleOptions) return undefined;
      const rel = policy.projectDirectory
        ? relativePosix(policy.projectDirectory, sourceFile.fileName)
        : sourceFile.fileName;
      return policy.ruleOptions(ruleId, rel)?.[option];
    },
    // details carries optional suggestion and related links, which index rules attach.
    report(node: Node, ruleId: string, message: string, contextualReason?: string, details?: ReportDetails) {
      const { line, character } = sourceFile.getLineAndCharacterOfPosition(node.getStart(sourceFile));
      hasReviewComments ??= reviewMarkers.some((marker) => sourceFile.text.includes(marker));
      const reason =
        (hasReviewComments && reviewedReason(sourceFile, line, ruleId)) ||
        contextualReason ||
        repeatedReviewContext(node, ruleId, checker, sourceFile);
      const finding: Finding = { file: sourceFile.fileName, line: line + 1, column: character + 1, ruleId, message };
      if (reason) finding.contextualReason = reason;
      if (details) Object.assign(finding, details);
      finding.hotPath = hotPathOf(node, program);
      if (isLoopRule(ruleId)) finding.impact = loopImpact(snapshot);
      findings.push(finding);
    },
  };
  const parallelReads = policy?.parallelReads;
  const checkParallelReads = parallelReads ? runParallelReads : undefined;
  function checkNode(node: Node): void {
    if (ts.isCallExpression(node)) {
      if (hasLastInsertId) checkLastInsertId(node, context);
      checkPromiseAwait(node, context);
      checkSortExtreme(node, context);
      checkPostgresCall(node, context);
      checkRedisCall(node, context);
      checkPasswordHashing(node, context);
      checkPgIntegrity(node, context);
      checkPrismaCall(node, context);
      checkPrismaIntegrity(node, context);
      checkDependentWrites(node, context);
      if (checkDrizzle) {
        checkDrizzleCall(node, context);
        checkWritePreflight(node, context);
      }
      checkOrmQuery(node, context);
      if (checkTransactionLoop) checkTransactionLoop(node, context);
      checkNodeBlockingCall(node, context, pendingBlockingCalls);
      checkCollectionCall(node, context);
      checkPoolCreation(node, context);
      checkIndexUsage(node, context);
      for (const check of callRules) check(node, context);
    } else if (ts.isPrefixUnaryExpression(node)) {
      // Unary plus converts request text to a number the same way Number(...) does.
      checkStreamErrors(node, context);
    } else if (ts.isTaggedTemplateExpression(node)) {
      checkPrismaRawTemplate(node, context);
      checkPostgresJsTemplate(node, context);
      checkLibraryTransactionEscape(node, context);
      checkOrmTaggedQuery(node, context);
      checkPostgresJsPaging(node, context);
      checkUnfilteredWriteTemplate(node, context);
    } else if (ts.isReturnStatement(node)) {
      checkPromiseReturnEscapesCatch(node, context);
      checkReturnInFinally(node, context);
      checkReturnNewline(node, context);
    } else if (ts.isNewExpression(node)) {
      checkPoolCreation(node, context);
      checkAwsClient(node, context);
      checkLangChainModel(node, context);
      if (checkRegExp) checkRebuiltRegExp(node, context);
    } else if (ts.isBinaryExpression(node) && node.operatorToken.kind === ts.SyntaxKind.EqualsToken) {
      checkCollectionAssignment(node, context);
      checkCacheAssignment(node, context);
    }
  }
  const runFullFileRules = !isTestSource(sourceFile.fileName);
  if (forEachSourceCandidate && !checkParallelReads) {
    // The JS watcher supplies its own cached visitor limited to core candidates.
    const useNativeFullFileCandidates = runFullFileRules && forEachSourceCandidate === program.forEachSourceCandidate;
    const cliReason = useNativeFullFileCandidates ? phase5CliReason(sourceFile, context) : undefined;
    forEachSourceCandidate(
      sourceFile,
      checkNode,
      useNativeFullFileCandidates
        ? (node) => {
            checkFrontendNode(node, context);
            checkPhase5PerfNode(node, sourceFile, context, cliReason);
          }
        : undefined,
    );
    if (pendingBlockingCalls?.length) flushBlockingCalls(pendingBlockingCalls, context);
    checkWorkbookDecodes(sourceFile, context);
    if (runFullFileRules && !useNativeFullFileCandidates) {
      checkFrontendFile(sourceFile, context);
      collectPhase5PerfFindings(sourceFile, context);
    }
  } else {
    const cliReason = runFullFileRules ? phase5CliReason(sourceFile, context) : undefined;
    function visit(node: Node): void {
      if (checkParallelReads && parallelReads && (ts.isBlock(node) || ts.isSourceFile(node))) {
        checkParallelReads(node, context, parallelReads);
      }
      checkNode(node);
      if (runFullFileRules) {
        checkFrontendNode(node, context);
        checkPhase5PerfNode(node, sourceFile, context, cliReason);
      }
      ts.forEachChild(node, visit);
    }
    visit(sourceFile);
    if (pendingBlockingCalls?.length) flushBlockingCalls(pendingBlockingCalls, context);
    checkWorkbookDecodes(sourceFile, context);
  }
  if (runFullFileRules) {
    checkNextPageFetches(sourceFile, context);
    checkFileRouteWebhooks(sourceFile, context);
    checkSeoFile(sourceFile, context);
  }
  return findings.sort(
    (left, right) =>
      (left.line ?? 0) - (right.line ?? 0) ||
      (left.column ?? 0) - (right.column ?? 0) ||
      left.ruleId.localeCompare(right.ruleId),
  );
}

export { analyzeFile };
