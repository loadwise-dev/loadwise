import { loggedFailureContext } from './logged-failure-context.js';
import { swallowedRejection } from './swallowed-rejections.js';
import { ts } from '../shared/analysis/compiler.js';
import { isUnshadowedGlobal, symbolOf } from '../shared/analysis/ast-semantics.js';
import { walkNodes } from './walk.js';
import { testPathKind, testPathKindInProject } from '../shared/analysis/execution-context.js';
import { generatedSource } from '../maintainability/quality/duplicates.js';
import { vendoredFolder } from './source-helpers.js';
import { declaredNames, declaresAnyName, onlyTouchesBrowserStorage } from './swallowed-storage.js';
import type { Exemption } from './swallowed-storage.js';
import type {
  Block,
  CallExpression,
  CatchClause,
  Expression,
  Identifier,
  Node,
  ParameterDeclaration,
  SignatureDeclaration,
  SourceFile,
  Statement,
  TryStatement,
} from 'typescript';
import type { CheckerAdapter, Finding } from '../shared/types.js';
import { normalizeSlashes } from '../shared/system/posix-path.js';
import { enclosingFunction } from '../shared/analysis/ast-helpers.js';
import {
  loggerNames,
  callOf,
  withoutWrappers,
  calleeNames,
  isLoggingCall,
  isCleanupCall,
  hasComment,
  insideCleanupPath,
  nextStatement,
  logExplainsFallback,
  hasExplanatoryLeadingComment,
  advice,
  reportsFailure,
} from './swallowed-error-helpers.js';

const javaScriptFile = /\.[cm]?jsx?$/i;
const bundleVersion = /^\/\*+!?\s*(?:\*\s*)?(?:@license\s+)?[\w@][\w@./-]*[ \t]+v?\d+\.\d+\.\d+\b/i;
// The whole comment webpack's minifier writes when it extracts licenses; the same words in prose are authored.
const bundleLicenseNotice = /^\/\*! For license information please see \S+\.LICENSE\.txt(?:\?\S*)? \*\/$/;
// `try { require('optional-dependency') } catch {}` is how an optional feature is detected.
function probesOptionalModule(tryBlock: Block): boolean {
  let found = false;
  walkNodes(tryBlock, (node: Node) => {
    if (!ts.isCallExpression(node)) return;
    const callee = node.expression;
    if (callee.kind === ts.SyntaxKind.ImportKeyword || (ts.isIdentifier(callee) && callee.text === 'require'))
      found = true;
  });
  return found;
}

// A per-item log inside a loop is a common way to keep going, so only a later statement in the same
// block counts.
function continuesAfter(tryStatement: TryStatement): boolean {
  const parent = tryStatement.parent;
  if (!ts.isBlock(parent) && !ts.isSourceFile(parent)) return false;
  return parent.statements.indexOf(tryStatement) < parent.statements.length - 1;
}

function declaresWithDefault(statement: Statement, name: string): boolean {
  return (
    ts.isVariableStatement(statement) &&
    statement.declarationList.declarations.some(
      (declaration) => ts.isIdentifier(declaration.name) && declaration.name.text === name && declaration.initializer,
    )
  );
}

// Statements of a try block, looking through blocks and ifs, when nothing but plain assignments to
// names happen.
function plainAssignments(statements: readonly Statement[]): string[] | undefined {
  const assignments: string[] = [];
  for (const statement of statements) {
    if (ts.isBlock(statement)) {
      const inner = plainAssignments(statement.statements);
      if (!inner) return;
      assignments.push(...inner);
    } else if (ts.isIfStatement(statement) && !statement.elseStatement) {
      const inner = plainAssignments([statement.thenStatement]);
      if (!inner) return;
      assignments.push(...inner);
    } else if (
      ts.isExpressionStatement(statement) &&
      ts.isBinaryExpression(statement.expression) &&
      statement.expression.operatorToken.kind === ts.SyntaxKind.EqualsToken &&
      ts.isIdentifier(statement.expression.left)
    )
      assignments.push(statement.expression.left.text);
    else return;
  }
  return assignments;
}

// `let font = fallback; try { font = load(); } catch {}`: the failure leaves the declared fallback
// in place.
function assignsOverDefault(tryStatement: TryStatement): boolean {
  const targets = plainAssignments(tryStatement.tryBlock.statements);
  if (!targets?.length || !ts.isBlock(tryStatement.parent)) return false;
  const earlier = tryStatement.parent.statements.slice(0, tryStatement.parent.statements.indexOf(tryStatement));
  return targets.every((target) => earlier.some((statement: Statement) => declaresWithDefault(statement, target)));
}

// `try { ... } catch {} return null;`: the caller receives a typed fallback result.
function returnsEmptyAfter(tryStatement: TryStatement): boolean {
  const next = nextStatement(tryStatement);
  if (!next || !ts.isReturnStatement(next)) return false;
  const value = next.expression && withoutWrappers(next.expression);
  return (
    !value ||
    value.kind === ts.SyntaxKind.NullKeyword ||
    value.kind === ts.SyntaxKind.FalseKeyword ||
    (ts.isNumericLiteral(value) && value.text === '0') ||
    (ts.isStringLiteralLike(value) && value.text === '') ||
    (ts.isArrayLiteralExpression(value) && value.elements.length === 0) ||
    (ts.isObjectLiteralExpression(value) && value.properties.length === 0) ||
    (ts.isIdentifier(value) && (value.text === 'undefined' || /(?:fallback|default)/i.test(value.text)))
  );
}

function returnsOnSuccess(tryBlock: Block): boolean {
  const owner = enclosingFunction(tryBlock);
  let found = false;
  walkNodes(tryBlock, (node: Node) => {
    if (ts.isReturnStatement(node) && enclosingFunction(node) === owner) found = true;
  });
  return found;
}

function allowsUndefinedFallback(owner: SignatureDeclaration): boolean {
  let returnType = owner.type;
  if (
    returnType &&
    ts.isTypeReferenceNode(returnType) &&
    ts.isIdentifier(returnType.typeName) &&
    returnType.typeName.text === 'Promise' &&
    ts.canHaveModifiers(owner) &&
    ts.getModifiers(owner)?.some((modifier) => modifier.kind === ts.SyntaxKind.AsyncKeyword)
  ) {
    returnType = returnType.typeArguments?.[0];
  }
  return Boolean(
    returnType &&
    ts.isUnionTypeNode(returnType) &&
    returnType.types.some((member) => member.kind === ts.SyntaxKind.UndefinedKeyword),
  );
}

// The declared return type allows the empty catch to fall through to undefined.
function hasDeclaredFallback(tryStatement: TryStatement): boolean {
  const { parent, tryBlock, finallyBlock } = tryStatement;
  if (finallyBlock || !ts.isBlock(parent) || continuesAfter(tryStatement)) return false;
  const owner = parent.parent;
  if (!ts.isFunctionLike(owner) || !allowsUndefinedFallback(owner)) return false;
  const last = tryBlock.statements.at(-1);
  if (!last || !ts.isReturnStatement(last) || !last.expression) return false;
  const value = withoutWrappers(last.expression);
  return !ts.isVoidExpression(value) && !(ts.isIdentifier(value) && value.text === 'undefined');
}

// `try { return parse(); } catch {} throw new Error()`, or a loop that tries each server and throws
// once all have
// failed: the failure still reaches the caller.
function rejectsMissingAssignment(statement: TryStatement, checker?: CheckerAdapter): boolean {
  const block = statement.parent;
  if (!checker || !ts.isBlock(block) || statement.finallyBlock || statement.tryBlock.statements.length !== 1)
    return false;
  const [target] = plainAssignments(statement.tryBlock.statements) ?? [];
  const previous = block.statements[block.statements.indexOf(statement) - 1];
  if (
    !target ||
    !previous ||
    !ts.isVariableStatement(previous) ||
    !previous.declarationList.declarations.some(
      (entry) => !entry.initializer && ts.isIdentifier(entry.name) && entry.name.text === target,
    )
  )
    return false;
  const guard = nextStatement(statement);
  if (!guard || !ts.isIfStatement(guard) || !reportsFailure(guard.thenStatement)) return false;
  const condition = guard.expression;
  return (
    ts.isBinaryExpression(condition) &&
    condition.operatorToken.kind === ts.SyntaxKind.EqualsEqualsEqualsToken &&
    ts.isIdentifier(condition.left) &&
    condition.left.text === target &&
    isUnshadowedGlobal(condition.right, 'undefined', checker)
  );
}

function throwsAfter(tryStatement: TryStatement): boolean {
  const body = tryStatement.parent;
  const loop =
    ts.isBlock(body) && ts.isIterationStatement(body.parent, false) && returnsOnSuccess(tryStatement.tryBlock)
      ? body.parent
      : undefined;
  return [tryStatement, loop].some((statement) => {
    const next = statement && nextStatement(statement);
    return next !== undefined && ts.isThrowStatement(next);
  });
}

// `while (true)` / `for (;;)`: the loop can only be left by returning, so no failure falls through
// to later code.
function isEndlessLoop(loop: Node): boolean {
  if (ts.isForStatement(loop)) return !loop.condition;
  return ts.isWhileStatement(loop) && loop.expression.kind === ts.SyntaxKind.TrueKeyword;
}

// A polling loop that returns from the try retries after a failure, so the log is the per-attempt
// record.
function retriesInLoop(tryStatement: TryStatement): boolean {
  const body = tryStatement.parent;
  return ts.isBlock(body) && isEndlessLoop(body.parent) && returnsOnSuccess(tryStatement.tryBlock);
}

// `(req, res, next) => { try { prepare(); } catch { log } next(); }`: middleware that cannot
// prepare its extra work still passes the request on.
function passesToNext(tryStatement: TryStatement): boolean {
  const next = nextStatement(tryStatement);
  const call = next && callOf(next);
  if (!call || !ts.isIdentifier(call.expression) || call.expression.text !== 'next') return false;
  const owner = enclosingFunction(tryStatement);
  return Boolean(owner?.parameters.some((parameter: ParameterDeclaration) => parameter.name.getText() === 'next'));
}

// A cache read or write that fails falls back to the source of truth, so only cache calls may be
// awaited.
function projectsKeys(node: CallExpression): boolean {
  const map = node.expression;
  const projection = node.arguments[0];
  if (
    !ts.isPropertyAccessExpression(map) ||
    map.name.text !== 'map' ||
    !projection ||
    !ts.isArrowFunction(projection) ||
    projection.parameters.length !== 1 ||
    !ts.isPropertyAccessExpression(projection.body) ||
    !ts.isIdentifier(projection.body.expression)
  )
    return false;
  const [{ name }] = projection.parameters;
  return ts.isIdentifier(name) && projection.body.expression.text === name.text;
}

function onlyAwaitsCache(tryBlock: Block, checker?: CheckerAdapter): boolean {
  const awaited: Expression[] = [];
  let otherCall = false;
  walkNodes(tryBlock, (node: Node) => {
    if (ts.isCallExpression(node) && !calleeNames(node).some((name) => /cache/i.test(name))) {
      if (
        projectsKeys(node) &&
        ts.isCallExpression(node.parent) &&
        calleeNames(node.parent).some((name) => /cache/i.test(name))
      )
        return;
      // Cache entries often carry an expiration timestamp.
      const callee = node.expression;
      if (
        !checker ||
        !ts.isPropertyAccessExpression(callee) ||
        callee.name.text !== 'now' ||
        !isUnshadowedGlobal(callee.expression, 'Date', checker)
      )
        otherCall = true;
    }
    if (ts.isAwaitExpression(node)) awaited.push(withoutWrappers(node.expression));
  });
  return (
    !otherCall &&
    awaited.length > 0 &&
    awaited.every(
      (expression) => ts.isCallExpression(expression) && calleeNames(expression).some((name) => /cache/i.test(name)),
    )
  );
}

function onlySerializesTelemetry(tryBlock: Block): boolean {
  if (!tryBlock.statements.length) return false;
  let hasStringify = false;
  let hasOtherCall = false;
  walkNodes(tryBlock, (node: Node) => {
    if (!ts.isCallExpression(node)) return;
    const names = calleeNames(node);
    if (names.join('.') === 'JSON.stringify') hasStringify = true;
    else if (!loggerNames.has(names[0]) && !(names[0] === 'this' && /^_?(?:logger|log)$/i.test(names[1] ?? '')))
      hasOtherCall = true;
  });
  return hasStringify && !hasOtherCall;
}

function usesErrorFallback(statement: TryStatement): boolean {
  const statements = statement.tryBlock.statements;
  if (!ts.isBlock(statement.parent) || statements.length !== 2) return false;
  const [read, assignment] = statements;
  if (!ts.isVariableStatement(read) || read.declarationList.declarations.length !== 1) return false;
  const [response] = read.declarationList.declarations;
  const value = response.initializer;
  if (
    !value ||
    !ts.isAwaitExpression(value) ||
    !ts.isCallExpression(value.expression) ||
    calleeNames(value.expression).at(-1) !== 'json' ||
    !ts.isIdentifier(response.name)
  )
    return false;
  const targets = plainAssignments([assignment]);
  if (!targets?.length || !ts.isExpressionStatement(assignment) || !ts.isBinaryExpression(assignment.expression))
    return false;
  const field = assignment.expression.right;
  if (
    !ts.isPropertyAccessExpression(field) ||
    !ts.isIdentifier(field.expression) ||
    field.expression.text !== response.name.text
  )
    return false;
  const previous = statement.parent.statements[statement.parent.statements.indexOf(statement) - 1];
  return !!previous && declaresWithDefault(previous, targets[0]);
}

const parserFunctions = new Set(['JSON.parse', 'atob', 'decodeURI', 'decodeURIComponent']);

function containsParser(tryBlock: Block): boolean {
  let found = false;
  walkNodes(tryBlock, (node: Node) => {
    if (ts.isCallExpression(node) && parserFunctions.has(calleeNames(node).join('.'))) found = true;
    if (ts.isNewExpression(node) && ts.isIdentifier(node.expression) && node.expression.text === 'URL') found = true;
  });
  return found;
}

function isParserCall(node: Node): boolean {
  return (
    (ts.isCallExpression(node) && parserFunctions.has(calleeNames(node).join('.'))) ||
    (ts.isNewExpression(node) && ts.isIdentifier(node.expression) && node.expression.text === 'URL')
  );
}

const PARSED_VALUE_USE_REASON =
  'A call or constructor in the try block uses the parsed value, so it can fail on its own and the fallback would hide that; confirm that is intended.';

// `try { save(); return JSON.parse(raw); } catch {}`: a call that neither feeds the parser nor uses what it
// produced can fail on its own, and the fallback would hide that failure. One that only uses what the parser
// produced is probably part of the parse, but nothing proves it, so it makes the exemption contextual.
function parseFallbackExemption(tryBlock: Block, checker?: CheckerAdapter): Exemption | undefined {
  const parsedDeclarations = new Set<Node>();
  walkNodes(tryBlock, (node: Node) => {
    if (ts.isVariableDeclaration(node) && ts.isIdentifier(node.name)) parsedDeclarations.add(node);
  });
  const parsedNames = declaredNames(tryBlock);
  // With a checker the identifier must resolve to a declaration from this try block, not a shadowing local.
  const isParsedName = (identifier: Identifier) => {
    if (!parsedNames.has(identifier.text)) return false;
    const declarations = checker && symbolOf(identifier, checker)?.declarations;
    return !declarations?.length || declarations.some((declaration) => parsedDeclarations.has(declaration));
  };
  const usesParsed = (call: Node) => {
    let found = false;
    walkNodes(call, (node: Node) => {
      if (ts.isIdentifier(node) && isParsedName(node)) found = true;
    });
    return found;
  };
  let usesParsedValue = false;
  let unrelated = false;
  walkNodes(tryBlock, (node: Node) => {
    if (!ts.isCallExpression(node) && !ts.isNewExpression(node)) return;
    if (isParserCall(node)) return;
    const feedsParser = ts.findAncestor(node.parent, (ancestor) =>
      ancestor === tryBlock ? 'quit' : isParserCall(ancestor),
    );
    if (feedsParser) return;
    if (usesParsed(node)) usesParsedValue = true;
    else unrelated = true;
  });
  if (unrelated) return;
  return usesParsedValue ? { contextualReason: PARSED_VALUE_USE_REASON } : {};
}

function containsAwait(tryBlock: Block): boolean {
  let found = false;
  walkNodes(tryBlock, (node: Node) => {
    if (ts.isAwaitExpression(node)) found = true;
  });
  return found;
}

// The written value must come from the parser (`new URL(value).pathname`) or from a local the try declared for it.
function receivesParseResult(value: Expression, parsedNames: ReadonlySet<string>): boolean {
  let found = false;
  walkNodes(value, (node: Node) => {
    if (isParserCall(node) || (ts.isIdentifier(node) && parsedNames.has(node.text))) found = true;
  });
  return found;
}

// `let path = value; try { path = new URL(value).pathname; } catch {}`: a value that does not parse
// leaves the declared variable as it was. Property targets are excluded because they may leave a
// half-converted object behind, and so is `let user;`, which leaves nothing usable behind. An unrelated call such
// as `save()` beside the parse could fail on its own, so that stays reported.
function parsesIntoDeclaredVariable(tryStatement: TryStatement, checker?: CheckerAdapter): Exemption | undefined {
  const { parent, tryBlock } = tryStatement;
  if (!ts.isBlock(parent) || containsAwait(tryBlock) || !containsParser(tryBlock)) return;
  const exemption = parseFallbackExemption(tryBlock, checker);
  if (!exemption) return;
  const earlier = parent.statements.slice(0, parent.statements.indexOf(tryStatement));
  const parsedNames = declaredNames(tryBlock);
  let targets = 0;
  let foreignWrite = false;
  walkNodes(tryBlock, (node: Node) => {
    if (!ts.isBinaryExpression(node) || node.operatorToken.kind !== ts.SyntaxKind.EqualsToken) return;
    targets += 1;
    if (!receivesParseResult(node.right, parsedNames)) foreignWrite = true;
    const target = node.left;
    const declared =
      ts.isIdentifier(target) &&
      earlier.some(
        (statement: Statement) =>
          ts.isVariableStatement(statement) &&
          !(statement.declarationList.flags & ts.NodeFlags.Const) &&
          statement.declarationList.declarations.some(
            (declaration) =>
              ts.isIdentifier(declaration.name) &&
              declaration.name.text === target.text &&
              declaration.initializer !== undefined,
          ),
      );
    if (!declared) foreignWrite = true;
  });
  return targets > 0 && !foreignWrite ? exemption : undefined;
}

// Whether `return value;` or `continue` leaves the function or loop on success. A `break` is left out
// because it ends a retry or search loop rather than producing a result.
function exitsOnSuccess(tryBlock: Block): boolean {
  const owner = enclosingFunction(tryBlock);
  let found = false;
  walkNodes(tryBlock, (node: Node) => {
    if (enclosingFunction(node) !== owner) return;
    if (ts.isReturnStatement(node) && node.expression) found = true;
    if (!ts.isContinueStatement(node) || node.label) return;
    const loop = ts.findAncestor(node, (ancestor) => ts.isIterationStatement(ancestor, false));
    if (loop && loop.pos < tryBlock.pos) found = true;
  });
  return found;
}

// Code that follows the try, possibly after leaving enclosing blocks, is the alternative route.
function hasCodeAfter(tryStatement: TryStatement): boolean {
  for (let node: Node = tryStatement; node.parent && !ts.isFunctionLike(node.parent); node = node.parent) {
    const parent = node.parent;
    if (!ts.isBlock(parent) && !ts.isSourceFile(parent)) continue;
    if (parent.statements.findIndex((statement) => statement === node) < parent.statements.length - 1) return true;
  }
  return false;
}

// `try { return JSON.parse(raw); } catch {} return fallback;`: when the try parses input and success
// leaves the function or loop, the code after it only runs as the deliberate alternative. Without a
// parser, or with other calls beside it, the failure could equally be a lost side effect, so those stay reported. An await means the
// block does other work (a fetch, a read) whose failure the fallback would hide.
function fallsBackAfterSuccessExit(tryStatement: TryStatement, checker?: CheckerAdapter): Exemption | undefined {
  const { tryBlock, finallyBlock } = tryStatement;
  if (finallyBlock || containsAwait(tryBlock) || !containsParser(tryBlock)) return;
  if (!exitsOnSuccess(tryBlock) || !hasCodeAfter(tryStatement)) return;
  return parseFallbackExemption(tryBlock, checker);
}

// `let success = false; try { run(); success = true; } catch { log } record(success);`
const OUTCOME_FLAG_SHADOW_REASON =
  'Without type information a later read of the flag may be a different variable with the same name; confirm the code after the try reads this flag.';

function recordsOutcomeFlag(tryStatement: TryStatement, checker?: CheckerAdapter): Exemption | undefined {
  const { parent, tryBlock } = tryStatement;
  const last = tryBlock.statements.at(-1);
  if (!ts.isBlock(parent) || !last || !ts.isExpressionStatement(last)) return;
  const assignment = last.expression;
  if (
    !ts.isBinaryExpression(assignment) ||
    assignment.operatorToken.kind !== ts.SyntaxKind.EqualsToken ||
    !ts.isIdentifier(assignment.left) ||
    !(assignment.right.kind === ts.SyntaxKind.TrueKeyword)
  )
    return;
  const flag = assignment.left.text;
  const index = parent.statements.indexOf(tryStatement);
  const declaredFalse = parent.statements
    .slice(0, index)
    .some(
      (statement: Statement) =>
        ts.isVariableStatement(statement) &&
        statement.declarationList.declarations.some(
          (declaration) =>
            ts.isIdentifier(declaration.name) &&
            declaration.name.text === flag &&
            declaration.initializer?.kind === ts.SyntaxKind.FalseKeyword,
        ),
    );
  const flagSymbol = checker && symbolOf(assignment.left, checker);
  const isSameFlag = (identifier: Identifier) =>
    !checker ||
    !flagSymbol ||
    ts.isShorthandPropertyAssignment(identifier.parent) ||
    symbolOf(identifier, checker) === flagSymbol;
  const later = parent.statements.slice(index + 1);
  if (!declaredFalse || !readsBeforeOverwrite(later, flag, isSameFlag)) return;
  // Without a checker a read of the same name may be a different variable, so only a name that nothing after the
  // try declares again is known to be the flag.
  const mayBeShadowed = !flagSymbol && later.some((statement) => declaresAnyName(statement, new Set([flag])));
  return mayBeShadowed ? { contextualReason: OUTCOME_FLAG_SHADOW_REASON } : {};
}

// `return { ok: true }` names a property, and `ok = true; record(ok)` reads a value the catch never chose.
function readsBeforeOverwrite(
  statements: readonly Statement[],
  flag: string,
  isSameFlag: (identifier: Identifier) => boolean,
): boolean {
  let outcome: 'read' | 'overwritten' | undefined;
  for (const statement of statements)
    walkNodes(statement, (node: Node) => {
      if (outcome || !ts.isIdentifier(node) || node.text !== flag || !isSameFlag(node)) return;
      outcome = flagUse(node);
      return outcome !== undefined;
    });
  return outcome === 'read';
}

function flagUse(identifier: Identifier): 'read' | 'overwritten' | undefined {
  const parent = identifier.parent;
  if (
    (ts.isPropertyAssignment(parent) && parent.name === identifier) ||
    (ts.isPropertyAccessExpression(parent) && parent.name === identifier) ||
    (ts.isVariableDeclaration(parent) && parent.name === identifier) ||
    ts.isParameter(parent)
  )
    return undefined;
  const assigned =
    ts.isBinaryExpression(parent) &&
    parent.left === identifier &&
    parent.operatorToken.kind === ts.SyntaxKind.EqualsToken;
  return assigned ? 'overwritten' : 'read';
}

interface Swallow {
  kind: 'empty' | 'logs';
  contextualReason?: string;
}

function swallowKind(sourceFile: SourceFile, clause: CatchClause, checker?: CheckerAdapter): Swallow | undefined {
  const tryStatement = clause.parent;
  const statements = clause.block.statements;
  if (hasComment(sourceFile, clause.block)) return;
  // A comment directly above the try, such as "non-blocking", explains the catch only when it mentions error/fallback handling.
  if (hasExplanatoryLeadingComment(sourceFile, tryStatement.pos)) return;
  if (probesOptionalModule(tryStatement.tryBlock) || insideCleanupPath(tryStatement)) return;
  if (tryStatement.tryBlock.statements.length && tryStatement.tryBlock.statements.every(isCleanupCall)) return;
  if (
    assignsOverDefault(tryStatement) ||
    throwsAfter(tryStatement) ||
    returnsEmptyAfter(tryStatement) ||
    rejectsMissingAssignment(tryStatement, checker)
  )
    return;
  if (retriesInLoop(tryStatement) || passesToNext(tryStatement)) return;
  const exemptions = [
    onlyTouchesBrowserStorage(tryStatement.tryBlock, checker),
    fallsBackAfterSuccessExit(tryStatement, checker),
    recordsOutcomeFlag(tryStatement, checker),
    parsesIntoDeclaredVariable(tryStatement, checker),
  ].filter((exemption) => exemption !== undefined);
  if (exemptions.some((exemption) => !exemption.contextualReason)) return;
  const exemptionReason = exemptions[0]?.contextualReason;
  if (onlyAwaitsCache(tryStatement.tryBlock, checker) || onlySerializesTelemetry(tryStatement.tryBlock)) return;
  if (!statements.length) {
    if (hasDeclaredFallback(tryStatement) || usesErrorFallback(tryStatement)) return;
    return { kind: 'empty', contextualReason: exemptionReason };
  }
  if (statements.every(isLoggingCall) && continuesAfter(tryStatement) && !logExplainsFallback(statements))
    return { kind: 'logs', contextualReason: exemptionReason ?? loggedFailureContext(clause, checker) };
}

// Preserved version banners and bundler license references identify copied builds. A plain license
// comment or mention is also common in authored JavaScript, so it is insufficient by itself.
function hasBundleBanner(sourceFile: SourceFile, file: string): boolean {
  if (!javaScriptFile.test(file)) return false;
  const text = sourceFile.text;
  const [first] = ts.getLeadingCommentRanges(text, text.startsWith('#!') ? text.indexOf('\n') + 1 : 0) ?? [];
  if (!first) return false;
  const comment = text.slice(first.pos, first.end);
  return (
    bundleLicenseNotice.test(comment) ||
    (bundleVersion.test(comment) && (comment.startsWith('/*!') || /@license\b/.test(comment)))
  );
}

function swallowedErrorApplies(sourceFile: SourceFile, file: string, isGenerated?: boolean): boolean {
  return (
    !testPathKind(file) &&
    !testPathKindInProject(sourceFile.fileName) &&
    !vendoredFolder.test(normalizeSlashes(file)) &&
    !hasBundleBanner(sourceFile, file) &&
    !(isGenerated ?? generatedSource(sourceFile, file))
  );
}

function checkSwallowedErrors(
  sourceFile: SourceFile,
  file: string,
  isGenerated?: boolean,
  checker?: CheckerAdapter,
): Finding[] {
  if (!swallowedErrorApplies(sourceFile, file, isGenerated)) return [];
  const findings: Finding[] = [];
  walkNodes(sourceFile, (node: Node) => {
    if (ts.isCatchClause(node)) {
      const swallow = swallowKind(sourceFile, node, checker);
      if (!swallow) return;
      const { kind, contextualReason } = swallow;
      const position = sourceFile.getLineAndCharacterOfPosition(node.getStart(sourceFile));
      findings.push({
        file,
        line: position.line + 1,
        column: position.character + 1,
        ruleId: 'swallowed-error',
        message:
          (kind === 'empty'
            ? 'This catch block is empty.'
            : 'This catch block only logs the error and the code after it continues.') + advice,
        contextualReason,
      });
      return;
    }
    if (ts.isCallExpression(node)) {
      const finding = swallowedRejection(node, sourceFile, file, checker);
      if (finding) findings.push(finding);
    }
  });
  return findings;
}

export { checkSwallowedErrors, swallowedErrorApplies };
