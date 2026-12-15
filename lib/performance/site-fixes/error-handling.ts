import {
  requireReview,
  ts,
  ancestor,
  hasMultilineTemplate,
  lineStart,
  indentationAt,
  mentionsIdentifier,
} from './helpers.js';
import { GUARDED_CALLBACK_MESSAGE } from '../async/async-errors.js';
import { unwrapExpression } from '../../shared/analysis/ast-semantics.js';
import { bindsName } from './collection-helpers.js';
import { isConstDeclaration } from '../../shared/analysis/ast-helpers.js';
import type { ArrowFunction, FunctionExpression, Identifier, Node, SourceFile, Statement } from 'typescript';
import type { FixResult, SiteFixInput, TextEdit } from '../../shared/types.js';

const DEFAULT_INDENT_UNIT = '  ';
interface LogBindings {
  loggers: Identifier[];
  errorCalls: Identifier[];
  evalScopes: Node[];
  consoles: Identifier[];
}
const logBindingsByFile = new WeakMap<SourceFile, LogBindings>();

function lineOf(sourceFile: SourceFile, offset: number): number {
  return sourceFile.getLineAndCharacterOfPosition(offset).line;
}

// The flagged async arrow or function expression; the finding points at its first token.
function flaggedFunction(node: Node): ArrowFunction | FunctionExpression | undefined {
  if (!node) return;
  const start = node.getStart();
  return ancestor(
    node,
    (current): current is ArrowFunction | FunctionExpression =>
      (ts.isArrowFunction(current) || ts.isFunctionExpression(current)) && current.getStart() === start,
  );
}

// Replaces the statements of a multi-line block body with the same statements inside try/catch.
function wrapBodyEdit(
  fn: ArrowFunction | FunctionExpression,
  catchStatement: string,
  tryLogger = false,
): TextEdit | undefined {
  const body = fn.body;
  if (!body || !ts.isBlock(body) || body.statements.length === 0) return;
  const sourceFile = fn.getSourceFile();
  const text = sourceFile.text;
  // Re-indenting lines would change the content of a multi-line template literal.
  if (hasMultilineTemplate(sourceFile, body.getStart(), body.end)) return;
  const first = body.statements[0];
  const last = body.statements[body.statements.length - 1];
  const openLine = lineOf(sourceFile, body.getStart());
  const closeLine = lineOf(sourceFile, body.end - 1);
  if (lineOf(sourceFile, first.getStart()) === openLine || lineOf(sourceFile, last.end) === closeLine) return;
  const statementIndent = indentationAt(text, first.getStart());
  const closeIndent = indentationAt(text, body.end - 1);
  const unit = statementIndent.startsWith(closeIndent)
    ? statementIndent.slice(closeIndent.length) || DEFAULT_INDENT_UNIT
    : DEFAULT_INDENT_UNIT;
  const start = lineStart(text, first.getStart());
  const statements = text
    .slice(start, last.end)
    .split('\n')
    .map((line) => (line.trim() ? unit + line : line));
  const wrapped = [
    `${statementIndent}try {`,
    ...statements,
    `${statementIndent}} catch (error) {`,
    ...(tryLogger
      ? ['try {', `${unit}await logger.error(error);`, '} catch {', `${unit}${catchStatement}`, '}']
      : [catchStatement]
    ).map((line) => statementIndent + unit + line),
    `${statementIndent}}`,
  ].join('\n');
  return { start, end: last.end, text: wrapped };
}

function routeTryCatch({ node }: SiteFixInput): FixResult | undefined {
  if (!node) return;
  const fn = flaggedFunction(node);
  if (!fn || fn.parameters.length !== 2) return;
  if (fn.parameters.some((parameter) => parameter.dotDotDotToken || parameter.questionToken || parameter.initializer))
    return;
  // A new parameter could collide with a declaration or shadow an outer binding.
  if (mentionsIdentifier(fn, 'next')) return;
  const wrap = wrapBodyEdit(fn, 'next(error);');
  if (!wrap) return;
  const response = fn.parameters[1];
  return {
    edits: [{ start: response.end, end: response.end, text: ', next' }, wrap],
    note: 'Errors from the handler now reach the Express error middleware through next(error). Check that a response is not already sent before the error, and type `next` as NextFunction if the parameters are annotated.',
  };
}

// A class property or a parameter in a sibling function is not a free variable
// in the inserted catch. Use a module logger only when its binding is unambiguous.
function logBindings(sourceFile: SourceFile): LogBindings {
  const known = logBindingsByFile.get(sourceFile);
  if (known) return known;
  const result: LogBindings = { loggers: [], errorCalls: [], evalScopes: [], consoles: [] };
  (function visit(node: Node): void {
    if (ts.isCallExpression(node)) {
      const callee = unwrapExpression(node.expression);
      if (ts.isIdentifier(callee) && callee.text === 'eval' && !node.questionDotToken)
        result.evalScopes.push(ts.findAncestor(node, ts.isFunctionLike) ?? sourceFile);
    }
    if (ts.isIdentifier(node) && (node.text === 'console' || node.text === 'globalThis' || node.text === 'logger')) {
      const parent = node.parent;
      if (
        bindsName(node) ||
        ((ts.isEnumDeclaration(parent) || ts.isModuleDeclaration(parent) || ts.isImportEqualsDeclaration(parent)) &&
          parent.name === node)
      ) {
        if (node.text !== 'logger') result.consoles.push(node);
        else result.loggers.push(node);
      } else if (
        node.text === 'logger' &&
        ts.isPropertyAccessExpression(parent) &&
        parent.expression === node &&
        parent.name.text === 'error' &&
        !parent.questionDotToken &&
        ts.isCallExpression(parent.parent) &&
        !parent.parent.questionDotToken &&
        parent.parent.expression === parent
      ) {
        result.errorCalls.push(node);
      }
    }
    ts.forEachChild(node, visit);
  })(sourceFile);
  logBindingsByFile.set(sourceFile, result);
  return result;
}

function encloses(scope: Node, use: Node): boolean {
  return scope.pos <= use.pos && scope.end >= use.end;
}

// Compare the declaration's lexical scope with the proposed catch or an existing call.
// A var declaration can escape a sibling block, but a catch parameter cannot.
function couldBind(use: Node, id: Identifier): boolean {
  let decl: Node = id.parent;
  while (ts.isBindingElement(decl)) decl = decl.parent.parent;
  if (ts.isMethodDeclaration(decl) || ts.isGetAccessorDeclaration(decl) || ts.isSetAccessorDeclaration(decl))
    return false;
  if (ts.isParameter(decl)) return encloses(decl.parent, use);
  if (ts.isFunctionExpression(decl) || ts.isClassExpression(decl)) return encloses(decl, use);
  if (ts.isVariableDeclaration(decl) && ts.isCatchClause(decl.parent)) return encloses(decl.parent, use);
  const lexical = !ts.isVariableDeclaration(decl) || !!(decl.parent.flags & ts.NodeFlags.BlockScoped);
  const owner = ts.findAncestor(
    decl.parent,
    (scope) =>
      ts.isFunctionLike(scope) ||
      ts.isSourceFile(scope) ||
      ts.isModuleBlock(scope) ||
      (lexical && (ts.isBlock(scope) || ts.isCaseBlock(scope) || ts.isIterationStatement(scope, false))),
  );
  return !owner || encloses(owner, use);
}

function hasModuleLogger(fn: Node, { loggers, errorCalls }: LogBindings): boolean {
  const visible = loggers.filter((id) => couldBind(fn, id));
  if (visible.length !== 1) return false;
  const binding = visible[0].parent;
  if (ts.isVariableDeclaration(binding)) {
    return (
      isConstDeclaration(binding) &&
      ts.isSourceFile(binding.parent.parent.parent) &&
      binding.end < fn.getStart() &&
      (binding.initializer
        ? ts.isIdentifier(binding.initializer) && binding.initializer.text === 'console'
        : binding.type?.kind === ts.SyntaxKind.AnyKeyword)
    );
  }
  if (
    !errorCalls.some(
      (call) =>
        !ts.findAncestor(call, ts.isWithStatement) && !loggers.some((id) => id !== visible[0] && couldBind(call, id)),
    )
  )
    return false;
  if (ts.isImportClause(binding)) return !binding.isTypeOnly;
  if (ts.isNamespaceImport(binding)) return !binding.parent.isTypeOnly;
  return ts.isImportSpecifier(binding) && !binding.isTypeOnly && !binding.parent.parent.isTypeOnly;
}

function containsOwnAwait(statement: Statement): boolean {
  let found = false;
  (function visit(node: Node): void {
    if (found || ts.isFunctionLike(node)) return;
    if (ts.isAwaitExpression(node) || (ts.isForOfStatement(node) && node.awaitModifier)) found = true;
    else ts.forEachChild(node, visit);
  })(statement);
  return found;
}

function callbackTryCatch({ node, finding }: SiteFixInput): FixResult | undefined {
  if (!node || finding.message === GUARDED_CALLBACK_MESSAGE) return;
  const fn = flaggedFunction(node);
  if (!fn || !ts.isBlock(fn.body) || ts.findAncestor(fn, ts.isWithStatement)) return;
  // Trailing work can be success-only or cleanup. Leave that failure policy to the author.
  const last = fn.body.statements[fn.body.statements.length - 1];
  if (!last || !containsOwnAwait(last)) return;
  const bindings = logBindings(fn.getSourceFile());
  if (bindings.consoles.some((id) => couldBind(fn, id))) return;
  if (bindings.evalScopes.some((scope) => encloses(scope, fn))) return;
  // A classic script can share a lexical `console` with another file. Awaiting
  // the direct logger call preserves its receiver and catches failed lookups,
  // synchronous throws and rejected promises without reading a getter twice.
  const wrap = wrapBodyEdit(fn, 'globalThis.console.error(error);', hasModuleLogger(fn, bindings));
  if (!wrap) return;
  return {
    edits: [wrap],
    note: 'A rejection inside the callback is now logged instead of becoming an unhandled rejection. Add any retry, cleanup or alerting the callback needs.',
  };
}

export default {
  'async-route-unhandled-rejection': requireReview(
    'The handler now forwards its errors to next(error), which changes how failed requests are answered.',
    routeTryCatch,
  ),
  'async-callback-unhandled-rejection': requireReview(
    'The callback now catches and logs its errors, which changes what happens when it fails.',
    callbackTryCatch,
  ),
};
