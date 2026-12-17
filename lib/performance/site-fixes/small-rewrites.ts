import { syntaxKindMap, syntaxKindSet } from '../../shared/analysis/compiler.js';
import { ts, textOf, replaceNode, calleeCall, hasCommentBetween, requireReview } from './helpers.js';
import { effectiveProperty, staticMemberName } from '../../shared/analysis/ast-semantics.js';
import { awaitedResult, outsideWrappers } from '../query-loops/query-results.js';
import type {
  BinaryExpression,
  BindingName,
  CallExpression,
  Expression,
  ImportClause,
  Node,
  Statement,
} from 'typescript';
import type { FixResult, SiteFixInput } from '../../shared/types.js';
import { hasBitFlag } from '../../shared/analysis/ast-helpers.js';

// --- json-roundtrip-clone ---

function isJsonCall(node: Node, methodName: string): node is CallExpression {
  if (!ts.isCallExpression(node) || ts.isOptionalChain(node)) return false;
  const callee = ts.skipOuterExpressions(node.expression);
  return (
    staticMemberName(callee) === methodName &&
    (ts.isPropertyAccessExpression(callee) || ts.isElementAccessExpression(callee)) &&
    ts.isIdentifier(callee.expression) &&
    callee.expression.text === 'JSON'
  );
}

function bindingHasName(binding: BindingName, name: string): boolean {
  if (ts.isIdentifier(binding)) return binding.text === name;
  return binding.elements.some((element) => ts.isBindingElement(element) && bindingHasName(element.name, name));
}

function declaresName(statement: Statement, name: string): boolean {
  if (ts.isVariableStatement(statement)) {
    return statement.declarationList.declarations.some((decl) => bindingHasName(decl.name, name));
  }
  if (ts.isFunctionDeclaration(statement) || ts.isClassDeclaration(statement)) return statement.name?.text === name;
  if (ts.isImportDeclaration(statement) && statement.importClause) return stmtHasBinding(statement.importClause, name);
  return false;
}

function scopeDeclaresName(scope: Node, name: string): boolean {
  if (ts.isFunctionLike(scope)) {
    if (scope.parameters.some((param) => bindingHasName(param.name, name))) return true;
    return (ts.isFunctionDeclaration(scope) || ts.isFunctionExpression(scope)) && scope.name?.text === name;
  }
  if (ts.isCatchClause(scope)) {
    return Boolean(scope.variableDeclaration && bindingHasName(scope.variableDeclaration.name, name));
  }
  if (ts.isForStatement(scope) || ts.isForInStatement(scope) || ts.isForOfStatement(scope)) {
    const { initializer } = scope;
    return Boolean(
      initializer &&
      ts.isVariableDeclarationList(initializer) &&
      initializer.declarations.some((declaration) => bindingHasName(declaration.name, name)),
    );
  }
  if (ts.isBlock(scope) || ts.isSourceFile(scope)) return scope.statements.some((st) => declaresName(st, name));
  if (ts.isCaseBlock(scope)) {
    return scope.clauses.some((clause) => clause.statements.some((st) => declaresName(st, name)));
  }
  return false;
}

function isIdentifierShadowed(node: Node, name: string): boolean {
  for (let current: Node | undefined = node.parent; current; current = current.parent) {
    if (scopeDeclaresName(current, name)) return true;
  }
  return false;
}

function stmtHasBinding(clause: ImportClause, name: string): boolean {
  if (clause.name?.text === name) return true;
  if (clause.namedBindings && ts.isNamedImports(clause.namedBindings)) {
    return clause.namedBindings.elements.some((element) => element.name.text === name);
  }
  return Boolean(
    clause.namedBindings && ts.isNamespaceImport(clause.namedBindings) && clause.namedBindings.name.text === name,
  );
}

function countIdentifierUses(scope: Node, name: string): number {
  let count = 0;
  (function visit(current: Node): void {
    if (ts.isIdentifier(current) && current.text === name) count++;
    ts.forEachChild(current, visit);
  })(scope);
  return count;
}

function hasSideEffectBefore(statement: Statement, target: CallExpression): boolean {
  let found = false;
  (function visit(node: Node): void {
    if (found || node.pos >= target.pos) return;
    if (node.end <= target.pos) {
      if (
        ts.isCallExpression(node) ||
        ts.isNewExpression(node) ||
        ts.isDeleteExpression(node) ||
        ts.isAwaitExpression(node) ||
        ts.isYieldExpression(node) ||
        ((ts.isPrefixUnaryExpression(node) || ts.isPostfixUnaryExpression(node)) &&
          (node.operator === ts.SyntaxKind.PlusPlusToken || node.operator === ts.SyntaxKind.MinusMinusToken)) ||
        (ts.isBinaryExpression(node) &&
          node.operatorToken.kind >= ts.SyntaxKind.FirstAssignment &&
          node.operatorToken.kind <= ts.SyntaxKind.LastAssignment)
      ) {
        found = true;
        return;
      }
    }
    ts.forEachChild(node, visit);
  })(statement);
  return found;
}

// The two-step rewrite moves the stringified argument into the parse call, so the parse must run whenever its statement does.
function runsUnconditionally(parse: CallExpression, statement: Statement): boolean {
  let child: Node = parse;
  for (let current: Node = parse.parent; current !== statement; child = current, current = current.parent) {
    if (ts.isFunctionLike(current)) return false;
    if (ts.isConditionalExpression(current) && current.condition !== child) return false;
    if (ts.isOptionalChain(current) && ts.isCallExpression(current) && current.expression !== child) return false;
    if (ts.isOptionalChain(current) && ts.isElementAccessExpression(current) && current.argumentExpression === child)
      return false;
    if (
      ts.isBinaryExpression(current) &&
      current.right === child &&
      (current.operatorToken.kind === ts.SyntaxKind.AmpersandAmpersandToken ||
        current.operatorToken.kind === ts.SyntaxKind.BarBarToken ||
        current.operatorToken.kind === ts.SyntaxKind.QuestionQuestionToken ||
        current.operatorToken.kind === ts.SyntaxKind.QuestionQuestionEqualsToken ||
        current.operatorToken.kind === ts.SyntaxKind.BarBarEqualsToken ||
        current.operatorToken.kind === ts.SyntaxKind.AmpersandAmpersandEqualsToken)
    )
      return false;
  }
  return true;
}

function twoStepStringify(
  parse: CallExpression,
  arg: Expression,
): { statement: Statement; value: Expression } | undefined {
  if (!ts.isIdentifier(arg)) return;
  const parseStatement = ts.findAncestor(parse, ts.isStatement);
  if (!parseStatement || (!ts.isBlock(parseStatement.parent) && !ts.isSourceFile(parseStatement.parent))) return;
  const siblings = parseStatement.parent.statements;
  const index = siblings.indexOf(parseStatement);
  if (index <= 0) return;
  const previous = siblings[index - 1];
  if (!ts.isVariableStatement(previous) || !hasBitFlag(previous.declarationList.flags, ts.NodeFlags.Const)) return;
  if (previous.declarationList.declarations.length !== 1) return;
  const [declaration] = previous.declarationList.declarations;
  if (!ts.isIdentifier(declaration.name) || declaration.name.text !== arg.text || !declaration.initializer) return;
  const stringify = ts.skipOuterExpressions(declaration.initializer);
  if (!isJsonCall(stringify, 'stringify') || stringify.arguments.length !== 1) return;
  const [value] = stringify.arguments;
  if (!isPlainJsonLiteral(value)) return;
  if (countIdentifierUses(parseStatement.parent, arg.text) !== 2) return;
  if (hasSideEffectBefore(parseStatement, parse)) return;
  // A loop header re-evaluates the parse, and with it the moved stringify argument, on every iteration. A for-in/of header
  // can also declare a binding that shadows the moved argument.
  if (
    ts.isWhileStatement(parseStatement) ||
    ts.isDoStatement(parseStatement) ||
    ts.isForStatement(parseStatement) ||
    ts.isForInStatement(parseStatement) ||
    ts.isForOfStatement(parseStatement)
  )
    return;
  if (!runsUnconditionally(parse, parseStatement)) return;
  return { statement: previous, value };
}

function isPlainJsonLiteral(expression: Expression): boolean {
  const value = ts.skipOuterExpressions(expression);
  if (
    ts.isStringLiteralLike(value) ||
    value.kind === ts.SyntaxKind.TrueKeyword ||
    value.kind === ts.SyntaxKind.FalseKeyword ||
    value.kind === ts.SyntaxKind.NullKeyword
  )
    return true;
  if (ts.isNumericLiteral(value)) return Number.isFinite(Number(value.text));
  if (
    ts.isPrefixUnaryExpression(value) &&
    value.operator === ts.SyntaxKind.MinusToken &&
    ts.isNumericLiteral(value.operand)
  )
    return Number.isFinite(Number(value.operand.text)) && Number(value.operand.text) !== 0;
  if (ts.isArrayLiteralExpression(value)) return value.elements.every(isPlainJsonLiteral);
  return (
    ts.isObjectLiteralExpression(value) &&
    value.properties.every((property) => {
      if (
        !ts.isPropertyAssignment(property) ||
        ts.isComputedPropertyName(property.name) ||
        ts.isPrivateIdentifier(property.name)
      )
        return false;
      return (
        property.name.text !== '__proto__' &&
        property.name.text !== 'toJSON' &&
        isPlainJsonLiteral(property.initializer)
      );
    })
  );
}

function jsonCloneFix({ node }: SiteFixInput): FixResult | undefined {
  if (!node) return;
  const parse = ts.findAncestor(node, (current): current is CallExpression => isJsonCall(current, 'parse'));
  if (!parse || parse.arguments.length !== 1) return;
  if (isIdentifierShadowed(parse, 'structuredClone')) return;
  const arg = ts.skipOuterExpressions(parse.arguments[0]);
  const note =
    'structuredClone keeps Dates, Maps, Sets and undefined values where the JSON round trip turned Dates into strings and dropped undefined; class instances lose their prototype in both. It throws on functions and symbols, which the round trip silently dropped.';
  if (isJsonCall(arg, 'stringify') && arg.arguments.length === 1) {
    const [value] = arg.arguments;
    if (!isPlainJsonLiteral(value)) return;
    return { edits: [replaceNode(parse, `structuredClone(${textOf(value)})`)], note, requiresReview: true };
  }
  const twoStep = twoStepStringify(parse, arg);
  if (!twoStep) return;
  const parseStatement = ts.findAncestor(parse, ts.isStatement);
  if (!parseStatement) return;
  // The stringify statement is deleted up to the parse, so only its value may hold a comment.
  const { text } = parse.getSourceFile();
  if (hasCommentBetween(text, twoStep.statement.getStart(), twoStep.value.getStart())) return;
  if (hasCommentBetween(text, twoStep.value.end, parseStatement.getStart())) return;
  return {
    edits: [
      { start: twoStep.statement.getStart(), end: parseStatement.getStart(), text: '' },
      replaceNode(parse, `structuredClone(${textOf(twoStep.value)})`),
    ],
    note,
    requiresReview: true,
  };
}

// --- return-newline ---

function returnNewlineFix({ node, text }: SiteFixInput): FixResult | undefined {
  if (!node || text === undefined) return;
  const statement = ts.findAncestor(node, ts.isReturnStatement);
  if (!statement || statement.expression || !ts.isBlock(statement.parent)) return;
  const siblings = statement.parent.statements;
  const next = siblings[siblings.indexOf(statement) + 1];
  if (!next || (!ts.isExpressionStatement(next) && !ts.isBlock(next))) return;
  const value = text.slice(next.getStart(), next.end);
  return {
    edits: [{ start: statement.end, end: next.end, text: ` ${value}${value.endsWith(';') ? '' : ';'}` }],
    note: 'The function used to return undefined here and now returns the value on the next line; the statements after it were unreachable before.',
    requiresReview: true,
  };
}

// --- prisma-count-for-existence ---

const EXISTS_WHEN_COUNT_ON_LEFT = syntaxKindMap(() => [
  [ts.SyntaxKind.GreaterThanToken, '0'],
  [ts.SyntaxKind.GreaterThanEqualsToken, '1'],
  [ts.SyntaxKind.ExclamationEqualsEqualsToken, '0'],
  [ts.SyntaxKind.ExclamationEqualsToken, '0'],
]);
const MISSING_WHEN_COUNT_ON_LEFT = syntaxKindMap(() => [
  [ts.SyntaxKind.LessThanEqualsToken, '0'],
  [ts.SyntaxKind.LessThanToken, '1'],
  [ts.SyntaxKind.EqualsEqualsEqualsToken, '0'],
  [ts.SyntaxKind.EqualsEqualsToken, '0'],
]);
// The same comparisons written with the count on the right-hand side.
const EXISTS_WHEN_COUNT_ON_RIGHT = syntaxKindMap(() => [
  [ts.SyntaxKind.LessThanToken, '0'],
  [ts.SyntaxKind.LessThanEqualsToken, '1'],
  [ts.SyntaxKind.ExclamationEqualsEqualsToken, '0'],
  [ts.SyntaxKind.ExclamationEqualsToken, '0'],
]);
const MISSING_WHEN_COUNT_ON_RIGHT = syntaxKindMap(() => [
  [ts.SyntaxKind.GreaterThanEqualsToken, '0'],
  [ts.SyntaxKind.GreaterThanToken, '1'],
  [ts.SyntaxKind.EqualsEqualsEqualsToken, '0'],
  [ts.SyntaxKind.EqualsEqualsToken, '0'],
]);
// Parents that already delimit the comparison, so the replacement needs no extra parentheses.
const DELIMITED_PARENTS = syntaxKindSet(() => [
  ts.SyntaxKind.IfStatement,
  ts.SyntaxKind.ReturnStatement,
  ts.SyntaxKind.VariableDeclaration,
  ts.SyntaxKind.ParenthesizedExpression,
  ts.SyntaxKind.ArrowFunction,
  ts.SyntaxKind.ExpressionStatement,
  ts.SyntaxKind.CallExpression,
  ts.SyntaxKind.ArrayLiteralExpression,
  ts.SyntaxKind.PropertyAssignment,
]);
const LOGICAL_OPERATORS = syntaxKindSet(() => [
  ts.SyntaxKind.AmpersandAmpersandToken,
  ts.SyntaxKind.BarBarToken,
  ts.SyntaxKind.QuestionQuestionToken,
]);

function existenceVerdict(comparison: BinaryExpression, count: Expression): 'exists' | 'missing' | undefined {
  const countOnLeft = comparison.left === count;
  let threshold = countOnLeft ? comparison.right : comparison.left;
  while (ts.isParenthesizedExpression(threshold)) threshold = threshold.expression;
  if (!ts.isNumericLiteral(threshold)) return;
  const operator = comparison.operatorToken.kind;
  const exists =
    (countOnLeft ? EXISTS_WHEN_COUNT_ON_LEFT : EXISTS_WHEN_COUNT_ON_RIGHT).get(operator) === threshold.text;
  const missing =
    (countOnLeft ? MISSING_WHEN_COUNT_ON_LEFT : MISSING_WHEN_COUNT_ON_RIGHT).get(operator) === threshold.text;
  if (exists) return 'exists';
  return missing ? 'missing' : undefined;
}

function needsParentheses(comparison: BinaryExpression): boolean {
  const parent = comparison.parent;
  if (ts.isBinaryExpression(parent)) return !LOGICAL_OPERATORS.has(parent.operatorToken.kind);
  return !DELIMITED_PARENTS.has(parent.kind);
}

function findFirstOptions(options: Expression | undefined, idField: string): string | undefined {
  const projection = `select: { ${idField}: true }`;
  if (!options) return `{ ${projection} }`;
  if (!ts.isObjectLiteralExpression(options) || effectiveProperty(options, 'select') !== undefined) return;
  const optionText = textOf(options);
  // Rebuilding the literal text would drop a comment, so those stay manual.
  if (/\/[/*]/.test(optionText)) return;
  if (!options.properties.length) return `{ ${projection} }`;
  const lastProperty = options.properties[options.properties.length - 1];
  return `${optionText.slice(0, lastProperty.end - options.getStart())}, ${projection} }`;
}

function countExistenceFix({ finding, node }: SiteFixInput): FixResult | undefined {
  if (!node) return;
  const call = calleeCall(node);
  if (!call || !ts.isPropertyAccessExpression(call.expression) || call.expression.name.text !== 'count') return;
  const delegate = call.expression.expression;
  if (!ts.isPropertyAccessExpression(delegate) || call.arguments.length > 1) return;
  const awaited = awaitedResult(call);
  if (!awaited) return;
  const count = outsideWrappers(awaited);
  const comparison = count.parent;
  if (!ts.isBinaryExpression(comparison)) return;
  const verdict = existenceVerdict(comparison, count);
  const { idField } = finding;
  if (!verdict || typeof idField !== 'string' || !idField) return;
  const options = findFirstOptions(call.arguments[0], idField);
  if (!options) return;
  const lookup = `(await ${textOf(delegate)}.findFirst(${options})) ${verdict === 'exists' ? '!==' : '==='} null`;
  return { edits: [replaceNode(comparison, needsParentheses(comparison) ? `(${lookup})` : lookup)] };
}

// --- typeorm-unused-count ---

const COUNT_METHOD_REPLACEMENTS = new Map([
  ['findAndCount', 'find'],
  ['findAndCountBy', 'findBy'],
  ['getManyAndCount', 'getMany'],
]);

function unusedCountFix({ node }: SiteFixInput): FixResult | undefined {
  if (!node) return;
  const call = calleeCall(node);
  if (!call || !ts.isPropertyAccessExpression(call.expression)) return;
  const replacement = COUNT_METHOD_REPLACEMENTS.get(call.expression.name.text);
  const awaited = awaitedResult(call);
  const binding = awaited && outsideWrappers(awaited).parent;
  if (!replacement || !binding || !ts.isVariableDeclaration(binding) || binding.type) return;
  if (!ts.isArrayBindingPattern(binding.name)) return;
  const [rows] = binding.name.elements;
  if (!rows || !ts.isBindingElement(rows) || !ts.isIdentifier(rows.name) || rows.initializer || rows.dotDotDotToken)
    return;
  return {
    edits: [replaceNode(binding.name, textOf(rows.name)), replaceNode(call.expression.name, replacement)],
  };
}

// --- return-in-finally ---

// A bare `return;` that ends both the finally block and the function only discards the pending
// result or error, so removing it changes nothing else. Any other return would let later code run,
// so it is left for a manual change.
function returnInFinallyFix({ node }: SiteFixInput): FixResult | undefined {
  if (!node) return;
  const statement = ts.findAncestor(node, ts.isReturnStatement);
  const finallyBlock = statement?.parent;
  const tryStatement = finallyBlock?.parent;
  if (!statement || statement.expression || !finallyBlock || !ts.isBlock(finallyBlock)) return;
  if (!tryStatement || !ts.isTryStatement(tryStatement)) return;
  if (tryStatement.finallyBlock !== finallyBlock || finallyBlock.statements.at(-1) !== statement) return;
  const functionBody = tryStatement.parent;
  if (
    !ts.isBlock(functionBody) ||
    !ts.isFunctionLike(functionBody.parent) ||
    functionBody.statements.at(-1) !== tryStatement
  )
    return;
  const { text } = statement.getSourceFile();
  if (hasCommentBetween(text, statement.getStart(), statement.end)) return;
  const leading = text.slice(statement.getFullStart(), statement.getStart());
  const start = leading.trim() ? statement.getStart() : statement.getFullStart();
  return {
    edits: [{ start, end: statement.end, text: '' }],
    note: 'Errors thrown in try or catch now reach the caller, and a return value from try is no longer discarded.',
  };
}

export default {
  'json-roundtrip-clone': jsonCloneFix,
  'return-in-finally': requireReview(
    'Errors that the finally block used to swallow now reach the caller.',
    returnInFinallyFix,
  ),
  'return-newline': returnNewlineFix,
  'prisma-count-for-existence': countExistenceFix,
  'typeorm-unused-count': unusedCountFix,
};
