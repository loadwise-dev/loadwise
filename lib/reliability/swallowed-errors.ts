import { swallowedRejection } from './swallowed-rejections.js';
import { ts } from '../shared/analysis/compiler.js';
import { isUnshadowedGlobal } from '../shared/analysis/ast-semantics.js';
import { walkNodes } from './walk.js';
import { testPathKind, testPathKindInProject } from '../shared/analysis/execution-context.js';
import { generatedSource } from '../maintainability/quality/duplicates.js';
import { vendoredFolder } from './source-helpers.js';
import type {
  Block,
  CallExpression,
  CatchClause,
  Expression,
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
  messageText,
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

function swallowKind(
  sourceFile: SourceFile,
  clause: CatchClause,
  checker?: CheckerAdapter,
): 'empty' | 'logs' | undefined {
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
  if (onlyAwaitsCache(tryStatement.tryBlock, checker) || onlySerializesTelemetry(tryStatement.tryBlock)) return;
  if (!statements.length)
    return hasDeclaredFallback(tryStatement) || usesErrorFallback(tryStatement) ? undefined : 'empty';
  if (statements.every(isLoggingCall) && continuesAfter(tryStatement) && !logExplainsFallback(statements))
    return 'logs';
}

// Input that is not valid JSON or base64 usually just means "no value supplied", so the default
// stays in use.
function parsesInput(tryBlock: Block): boolean {
  let found = false;
  walkNodes(tryBlock, (node: Node) => {
    if (!ts.isCallExpression(node)) return;
    const names = calleeNames(node);
    if (names.join('.') === 'JSON.parse' || ['atob', 'decodeURIComponent'].includes(names[0])) found = true;
  });
  return found;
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

function logsDerivedDisplay(block: Block): boolean {
  const [setup, output] = block.statements;
  if (
    block.statements.length !== 2 ||
    !ts.isVariableStatement(setup) ||
    setup.declarationList.declarations.length !== 1 ||
    !isLoggingCall(output)
  )
    return false;
  const [{ name, initializer }] = setup.declarationList.declarations;
  if (
    !ts.isIdentifier(name) ||
    !initializer ||
    !ts.isCallExpression(initializer) ||
    !/^(?:(?:format|render)(?:[A-Z]\w*)?|build\w*(?:Table|Report|Message))$/.test(calleeNames(initializer).at(-1) ?? '')
  )
    return false;
  if (initializer.arguments.some((arg) => !ts.isIdentifier(arg) && !ts.isPropertyAccessExpression(arg))) return false;
  const log = callOf(output);
  if (!log || log.arguments.length !== 1) return false;
  const [display] = log.arguments;
  const value =
    ts.isCallExpression(display) &&
    !display.arguments.length &&
    ts.isPropertyAccessExpression(display.expression) &&
    display.expression.name.text === 'toString'
      ? display.expression.expression
      : display;
  return ts.isIdentifier(value) && value.text === name.text;
}

function logsCacheInvalidation(statement: TryStatement, checker?: CheckerAdapter): boolean {
  if (!checker || !ts.isBlock(statement.parent)) return false;
  const previous = statement.parent.statements[statement.parent.statements.indexOf(statement) - 1];
  const next = nextStatement(statement);
  if (
    !previous ||
    !ts.isVariableStatement(previous) ||
    previous.declarationList.declarations.length !== 1 ||
    !(previous.declarationList.flags & ts.NodeFlags.Const) ||
    !next ||
    !ts.isReturnStatement(next) ||
    !next.expression ||
    !ts.isIdentifier(next.expression)
  )
    return false;
  const [{ name, initializer }] = previous.declarationList.declarations;
  if (
    !ts.isIdentifier(name) ||
    name.text !== next.expression.text ||
    !initializer ||
    !ts.isAwaitExpression(initializer)
  )
    return false;
  const steps = statement.tryBlock.statements;
  const last = steps.at(-1);
  if (
    !last ||
    !ts.isExpressionStatement(last) ||
    !ts.isAwaitExpression(last.expression) ||
    !steps.slice(0, -1).every(ts.isVariableStatement)
  )
    return false;
  const batch = callOf(last);
  if (
    !batch ||
    !ts.isPropertyAccessExpression(batch.expression) ||
    batch.expression.name.text !== 'allSettled' ||
    !isUnshadowedGlobal(batch.expression.expression, 'Promise', checker)
  )
    return false;
  const jobs = batch.arguments[0];
  if (!jobs || !ts.isCallExpression(jobs) || calleeNames(jobs).at(-1) !== 'map') return false;
  const mapper = jobs.arguments[0];
  if (!mapper || !ts.isArrowFunction(mapper) || !ts.isCallExpression(mapper.body)) return false;
  const chain = calleeNames(mapper.body);
  return (
    /^(?:del|delete|invalidate|evict)$/.test(chain.at(-1) ?? '') && chain.some((part) => /cache|redis/i.test(part))
  );
}

// Standalone JavaScript scans have no checker. Only accept a directly preceding
// const destructure so no intervening scope or assignment can change its meaning.
function adjacentRegisterBinding(block: Block, name: string) {
  const owner = block.parent;
  if (!ts.isTryStatement(owner)) return;
  const scope = owner.parent;
  if (!ts.isBlock(scope) && !ts.isSourceFile(scope)) return;
  const previous = scope.statements[scope.statements.indexOf(owner) - 1];
  if (!previous || !ts.isVariableStatement(previous) || !(previous.declarationList.flags & ts.NodeFlags.Const)) return;
  const [declaration] = previous.declarationList.declarations;
  if (!declaration || !ts.isObjectBindingPattern(declaration.name)) return;
  return declaration.name.elements.find(
    (binding) =>
      !binding.dotDotDotToken && !binding.initializer && ts.isIdentifier(binding.name) && binding.name.text === name,
  );
}

function explainsMissingModule(block: Block, message: string, checker?: CheckerAdapter): boolean {
  const register = block.statements.length === 1 && callOf(block.statements[0]);
  if (!register || !ts.isIdentifier(register.expression) || !/\bplease install\b/i.test(message)) return false;
  const binding = checker
    ? checker.getSymbolAtLocation(register.expression)?.valueDeclaration
    : adjacentRegisterBinding(block, register.expression.text);
  if (!binding || !ts.isBindingElement(binding) || (binding.propertyName ?? binding.name).getText() !== 'register')
    return false;
  const declaration = binding.parent.parent;
  if (
    !ts.isVariableDeclaration(declaration) ||
    !declaration.initializer ||
    !ts.isAwaitExpression(declaration.initializer)
  )
    return false;
  const module = declaration.initializer.expression;
  if (
    !ts.isCallExpression(module) ||
    module.expression.kind !== ts.SyntaxKind.ImportKeyword ||
    !module.arguments[0] ||
    !ts.isStringLiteralLike(module.arguments[0]) ||
    module.arguments[0].text !== 'node:module'
  )
    return false;
  const [loader] = register.arguments;
  if (!loader || !ts.isStringLiteralLike(loader) || !/^(?:@[\w.-]+\/)?[\w-]/.test(loader.text)) return false;
  const packageName = loader.text
    .split('/')
    .slice(0, loader.text.startsWith('@') ? 2 : 1)
    .join('/');
  return message.split(/[\s,`'"]+/).includes(packageName);
}

function loggedFailureContext(clause: CatchClause, checker?: CheckerAdapter): string | undefined {
  const block = clause.parent.tryBlock;
  if (parsesInput(block))
    return 'The try block parses input, so the logged failure may just mean no valid value was supplied.';
  const log = callOf(clause.block.statements[0]);
  if (!log) return;
  const message = messageText(log);
  if (/\b(?:display|displaying|rendering|formatting)\b/i.test(message) && logsDerivedDisplay(block))
    return 'The failed operation formats diagnostic output. Check whether it affects the underlying operation.';
  if (/\bcache invalidation\b/i.test(message) && logsCacheInvalidation(clause.parent, checker))
    return 'This cache cleanup follows a completed operation whose original result is returned. Verify the stale-data policy.';
  if (explainsMissingModule(block, message, checker))
    return 'The diagnostic explains how to install the missing registration dependency. Verify that startup can continue without it.';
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
      const kind = swallowKind(sourceFile, node, checker);
      if (!kind) return;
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
        contextualReason: kind === 'logs' ? loggedFailureContext(node, checker) : undefined,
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
