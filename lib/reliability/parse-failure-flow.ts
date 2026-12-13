// Decide whether an identified write can run after the parse fallback.
import { ts } from '../shared/analysis/compiler.js';
import { forEachExecutedNode, unwrapExpression } from '../shared/analysis/ast-semantics.js';
import type { CheckerAdapter } from '../shared/types.js';
import type { CallExpression, Node } from 'typescript';
import {
  callSites,
  directBodyCall,
  enclosingFunctions,
  executedOwner,
  isFunctionNode,
  isLive,
  isPublic,
  maxCallerDepth,
  mayExit,
  outermost,
  within,
} from './parse-failure-files.js';
import { isConstDeclaration, stableParameter } from './parse-failure-paths.js';
import type { Scan, Site, Write } from './types/parse-failure.js';

type CanUseCall = (call: CallExpression, readCall?: CallExpression) => boolean;

function guardedWrite(site: Site, write: CallExpression, checker: CheckerAdapter): boolean {
  if (site.guards.size === 0 || executedOwner(write) !== site.owner || write.getStart() < site.fallback.end)
    return false;
  for (let node: Node = write; node.parent && !isFunctionNode(node.parent); node = node.parent) {
    const branch = node.parent;
    if (!ts.isIfStatement(branch) || (branch.thenStatement !== node && branch.elseStatement !== node)) continue;
    const condition = unwrapExpression(branch.expression);
    const negated = ts.isPrefixUnaryExpression(condition) && condition.operator === ts.SyntaxKind.ExclamationToken;
    const flag = negated ? unwrapExpression(condition.operand) : condition;
    if (!ts.isIdentifier(flag)) continue;
    const declaration = checker.getSymbolAtLocation(flag)?.declarations?.[0];
    const failure = declaration && site.guards.get(declaration);
    if (failure !== undefined && (failure !== negated) !== (branch.thenStatement === node)) return true;
  }
  return false;
}

function runsUnconditionally(read: CallExpression, boundary: Node): boolean {
  for (let node: Node = read; node !== boundary; node = node.parent) {
    const parent = node.parent;
    if (!parent || ts.isOptionalChain(node)) return false;
    if (isFunctionNode(node) && ts.getModifiers(node)?.some((modifier) => modifier.kind === ts.SyntaxKind.AsyncKeyword))
      return false;
    if (ts.isConditionalExpression(parent) && parent.condition !== node) return false;
    if (
      ts.isBinaryExpression(parent) &&
      parent.right === node &&
      (parent.operatorToken.kind === ts.SyntaxKind.AmpersandAmpersandToken ||
        parent.operatorToken.kind === ts.SyntaxKind.BarBarToken ||
        parent.operatorToken.kind === ts.SyntaxKind.QuestionQuestionToken ||
        parent.operatorToken.kind === ts.SyntaxKind.AmpersandAmpersandEqualsToken ||
        parent.operatorToken.kind === ts.SyntaxKind.BarBarEqualsToken ||
        parent.operatorToken.kind === ts.SyntaxKind.QuestionQuestionEqualsToken)
    )
      return false;
  }
  return true;
}

function hasContinuation(start: Node, write: CallExpression, checker: CheckerAdapter): boolean {
  for (let node = start; node.parent && !isFunctionNode(node); node = node.parent) {
    if (ts.isTryStatement(node) && node.finallyBlock && !within(write, node) && mayExit(node.finallyBlock, checker))
      return false;
    const container = node.parent;
    if (
      !ts.isStatement(node) ||
      (!ts.isBlock(container) && !ts.isSourceFile(container) && !ts.isModuleBlock(container))
    )
      continue;
    const next = container.statements.find((statement) => within(write, statement));
    if (next === node) continue;
    if (next && next.pos < node.end) return false;
    for (const sibling of container.statements) {
      if (sibling.pos >= node.end && (!next || sibling.end <= next.pos) && mayExit(sibling, checker)) return false;
    }
    if (next) return !mayExit(next, checker, write);
  }
  return false;
}

function readBeforeWrite(read: CallExpression, write: CallExpression, checker: CheckerAdapter): boolean {
  if (executedOwner(read) !== executedOwner(write)) return false;
  if (write.arguments.some((argument) => within(read, argument))) return runsUnconditionally(read, write);
  const statement = ts.findAncestor(read, (node) => ts.isStatement(node));
  if (!statement || (!ts.isVariableStatement(statement) && !ts.isExpressionStatement(statement))) return false;
  const block = statement.parent;
  return (
    (ts.isBlock(block) || ts.isSourceFile(block) || ts.isModuleBlock(block)) &&
    statement.end <= write.getStart() &&
    within(write, block) &&
    runsUnconditionally(read, statement) &&
    !mayExit(statement, checker) &&
    hasContinuation(statement, write, checker)
  );
}

function argumentsMayExit(call: CallExpression, checker: CheckerAdapter): boolean {
  // Argument evaluation can stop execution before the callee is invoked.
  return call.arguments.some((argument) => mayExit(argument, checker));
}

// Follow called write helpers up to a call site where the read ran first.
function feeds(
  write: CallExpression,
  reads: readonly CallExpression[],
  scan: Scan,
  canUseCall: CanUseCall,
  depth = 0,
): boolean {
  if (argumentsMayExit(write, scan.checker)) return false;
  if (reads.some((read) => readBeforeWrite(read, write, scan.checker) && canUseCall(write, read))) return true;
  if (!canUseCall(write)) return false;
  const owner = executedOwner(write);
  return (
    owner !== undefined &&
    directBodyCall(write, owner, scan.checker) &&
    depth < maxCallerDepth &&
    callSites(owner, scan).some((call) => feeds(call, reads, scan, canUseCall, depth + 1))
  );
}

function opposedBranches(read: Node, write: Node): boolean {
  for (let branch = read.parent; branch && !isFunctionNode(branch); branch = branch.parent) {
    if (!ts.isIfStatement(branch) || !branch.elseStatement) continue;
    if (
      (within(read, branch.thenStatement) && within(write, branch.elseStatement)) ||
      (within(read, branch.elseStatement) && within(write, branch.thenStatement))
    )
      return true;
  }
  return false;
}

function controllingFlag(node: Node, scan: Scan): { declaration: Node; when: boolean } | undefined {
  for (let branch = node.parent; branch && !isFunctionNode(branch); node = branch, branch = branch.parent) {
    if (!ts.isIfStatement(branch) || (branch.thenStatement !== node && branch.elseStatement !== node)) continue;
    const condition = unwrapExpression(branch.expression);
    const negated = ts.isPrefixUnaryExpression(condition) && condition.operator === ts.SyntaxKind.ExclamationToken;
    const flag = negated ? unwrapExpression(condition.operand) : condition;
    if (!ts.isIdentifier(flag)) continue;
    const declaration = scan.checker.getSymbolAtLocation(flag)?.declarations?.[0];
    if (!declaration) continue;
    if (
      (ts.isParameter(declaration) && stableParameter(declaration, scan)) ||
      (ts.isVariableDeclaration(declaration) && isConstDeclaration(declaration))
    )
      return { declaration, when: (branch.thenStatement === node) !== negated };
  }
}

function opposingFlags(read: Node, write: Node, scan: Scan): boolean {
  const readFlag = controllingFlag(read, scan);
  if (!readFlag) return false;
  const writeFlag = controllingFlag(write, scan);
  return writeFlag?.declaration === readFlag.declaration && writeFlag.when !== readFlag.when;
}

function followsContinuingFallback(
  site: Site,
  call: CallExpression,
  scan: Scan,
  canUseCall: CanUseCall,
  depth = 0,
): boolean {
  if (!canUseCall(call) || argumentsMayExit(call, scan.checker)) return false;
  if (executedOwner(call) === site.owner)
    return (
      call.getStart() >= site.fallback.end &&
      !opposedBranches(site.report, call) &&
      !opposingFlags(site.report, call, scan) &&
      hasContinuation(ts.isCatchClause(site.fallback.parent) ? site.fallback : site.report, call, scan.checker) &&
      !guardedWrite(site, call, scan.checker)
    );
  const owner = executedOwner(call);
  return (
    owner !== undefined &&
    directBodyCall(call, owner, scan.checker) &&
    depth < maxCallerDepth &&
    callSites(owner, scan).some((caller) => followsContinuingFallback(site, caller, scan, canUseCall, depth + 1))
  );
}

function writesDuringFallback(
  site: Site,
  call: CallExpression,
  scan: Scan,
  canUseCall: CanUseCall,
  depth = 0,
): boolean {
  if (!canUseCall(call) || argumentsMayExit(call, scan.checker)) return false;
  if (within(call, site.fallback)) {
    let executed = false;
    forEachExecutedNode(site.fallback, (node) => {
      if (node === call) executed = true;
    });
    if (executed) return !mayExit(site.fallback, scan.checker, call);
  }
  const owner = executedOwner(call);
  return (
    owner !== undefined &&
    depth < maxCallerDepth &&
    directBodyCall(call, owner, scan.checker) &&
    callSites(owner, scan).some((caller) => writesDuringFallback(site, caller, scan, canUseCall, depth + 1))
  );
}

function followsFailure(site: Site, write: Write, scan: Scan, canUseCall: CanUseCall = () => true): boolean {
  const { call } = write;
  if (within(call, site.region) || !isLive(call, scan)) return false;
  if (writesDuringFallback(site, call, scan, canUseCall)) return true;
  if (within(call, site.fallback)) return false;
  if (executedOwner(call) === site.owner || (site.owner && within(call, site.owner)))
    return site.continues && followsContinuingFallback(site, call, scan, canUseCall);
  if ((!site.returnsDefault && !site.moduleState) || !site.owner) return false;
  const attempt = site.fallback.parent?.parent;
  if (attempt && ts.isTryStatement(attempt) && attempt.finallyBlock && mayExit(attempt.finallyBlock, scan.checker))
    return false;
  const owner = site.owner;
  const reads = callSites(owner, scan);
  if (reads.length > 0) {
    const completedReads = site.asyncFallback
      ? reads.filter((read) => ts.isAwaitExpression(outermost(read).parent))
      : reads;
    return feeds(call, completedReads, scan, canUseCall);
  }
  return (
    site.returnsDefault &&
    !site.asyncFallback &&
    canUseCall(call) &&
    !argumentsMayExit(call, scan.checker) &&
    isPublic(owner, scan) &&
    enclosingFunctions(call).some((enclosing) => isPublic(enclosing, scan))
  );
}

export { followsFailure };
