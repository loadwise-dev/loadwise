import { ts } from '../shared/analysis/compiler.js';
import { isUnshadowedGlobal } from '../shared/analysis/ast-semantics.js';
import { walkNodes } from './walk.js';
import type { Block, CatchClause, Node, TryStatement } from 'typescript';
import type { CheckerAdapter } from '../shared/types.js';
import { callOf, calleeNames, isLoggingCall, messageText, nextStatement } from './swallowed-error-helpers.js';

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

export function loggedFailureContext(clause: CatchClause, checker?: CheckerAdapter): string | undefined {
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
