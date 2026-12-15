import { syntaxKindSet, ts } from '../shared/analysis/compiler.js';
import { walkNodes } from './walk.js';
import {
  isAccess,
  isAssignmentOperator,
  isEqualityOperator,
  isIgnoredSource,
  isNegatedEquality,
  withoutParentheses,
} from './source-helpers.js';
import { staticMemberName, unwrapExpression } from '../shared/analysis/ast-semantics.js';
import type {
  BinaryExpression,
  CompilerOptions,
  ElementAccessExpression,
  Expression,
  ForStatement,
  Node,
  SourceFile,
  Statement,
  StringLiteralLike,
  SwitchStatement,
} from 'typescript';
import type { CheckerAdapter, Finding } from '../shared/types.js';
import { normalizeSlashes } from '../shared/system/posix-path.js';
import { isGlobalNamed } from '../shared/analysis/ast-helpers.js';

// The compiler only reports comparison mistakes in JavaScript when checking is switched on for the file.
const javascriptFile = /\.(?:[cm]?js|jsx)$/i;
const typeCheckPragma = /(?:\/\/|\/\*)\s*@ts-check\b/;
const typeofNames = ['undefined', 'object', 'boolean', 'number', 'bigint', 'string', 'symbol', 'function'];
const maxTypoDistance = 2;

interface Hit {
  at: Node;
  ruleId: string;
  message: string;
}

interface UnreachableRun {
  exit: Statement;
  unreachable: Statement[];
}

function isUncheckedJavascript(sourceFile: SourceFile, file: string, options: CompilerOptions): boolean {
  return javascriptFile.test(file) && options.checkJs !== true && !typeCheckPragma.test(sourceFile.text);
}

// --- assignment-in-condition ---

function conditionOf(node: Node): Expression | undefined {
  if (ts.isIfStatement(node) || ts.isWhileStatement(node) || ts.isDoStatement(node)) return node.expression;
  if (ts.isForStatement(node)) return node.condition;
  // A ternary's condition needs one pair of parentheses to hold an assignment at all (`x = y ? a : b`
  // assigns the whole ternary), so a second pair marks it as intended.
  if (ts.isConditionalExpression(node) && ts.isParenthesizedExpression(node.condition))
    return node.condition.expression;
}

function isLiteralValue(expression: Expression): boolean {
  return (
    ts.isNumericLiteral(expression) ||
    ts.isStringLiteralLike(expression) ||
    expression.kind === ts.SyntaxKind.TrueKeyword ||
    expression.kind === ts.SyntaxKind.FalseKeyword ||
    expression.kind === ts.SyntaxKind.NullKeyword ||
    (ts.isPrefixUnaryExpression(expression) && ts.isNumericLiteral(expression.operand))
  );
}

function memberRootName(expression: Expression): string | undefined {
  let current = expression;
  while (ts.isPropertyAccessExpression(current) || ts.isElementAccessExpression(current)) current = current.expression;
  return ts.isIdentifier(current) ? current.text : undefined;
}

// `while (node = node.parent)` walks a chain, which is the idiomatic use of an assignment as a condition.
function walksFromItself(left: Expression, right: Expression): boolean {
  return ts.isIdentifier(left) && memberRootName(right) === left.text;
}

// Only a right side that could just as well have been compared is reported; a call, `await` or `new` is
// the usual "assign and test" idiom.
function looksLikeComparison(left: Expression, right: Expression, inLoop: boolean): boolean {
  if (isLiteralValue(right) || ts.isIdentifier(right)) return true;
  const isMemberAccess = ts.isPropertyAccessExpression(right) || ts.isElementAccessExpression(right);
  return isMemberAccess && !inLoop && !walksFromItself(left, right);
}

function isAssignableTarget(expression: Expression): boolean {
  return (
    ts.isIdentifier(expression) || ts.isPropertyAccessExpression(expression) || ts.isElementAccessExpression(expression)
  );
}

function assignmentInCondition(node: Node): Hit | undefined {
  const condition = conditionOf(node);
  if (!condition || !ts.isBinaryExpression(condition)) return;
  if (condition.operatorToken.kind !== ts.SyntaxKind.EqualsToken || !isAssignableTarget(condition.left)) return;
  const inLoop = !ts.isIfStatement(node) && !ts.isConditionalExpression(node);
  if (!looksLikeComparison(condition.left, condition.right, inLoop)) return;
  return {
    at: condition,
    ruleId: 'assignment-in-condition',
    message:
      'This condition assigns with = instead of comparing, so it overwrites the variable and tests the assigned value. Use === to compare, or wrap the assignment in an extra pair of parentheses if it is intended.',
  };
}

// --- nan-comparison ---

function isNanReference(expression: Expression, checker: CheckerAdapter | undefined): boolean {
  const value = unwrapExpression(expression);
  if (ts.isIdentifier(value)) return isGlobalNamed(value, 'NaN', checker);
  if (!ts.isPropertyAccessExpression(value) && !ts.isElementAccessExpression(value)) return false;
  const owner = unwrapExpression(value.expression);
  return staticMemberName(value) === 'NaN' && ts.isIdentifier(owner) && isGlobalNamed(owner, 'Number', checker);
}

// Which sides of an equality comparison are NaN, or undefined when it is no comparison with NaN.
function nanSides(
  binary: BinaryExpression,
  checker: CheckerAdapter | undefined,
): { leftIsNan: boolean; rightIsNan: boolean } | undefined {
  if (!isEqualityOperator(binary.operatorToken.kind)) return;
  const leftIsNan = isNanReference(binary.left, checker);
  const rightIsNan = isNanReference(binary.right, checker);
  return leftIsNan || rightIsNan ? { leftIsNan, rightIsNan } : undefined;
}

// The operand compared against NaN, or undefined when neither side is NaN or both are.
function nanComparedOperand(binary: BinaryExpression, checker?: CheckerAdapter): Expression | undefined {
  const sides = nanSides(binary, checker);
  if (!sides || sides.leftIsNan === sides.rightIsNan) return;
  return sides.leftIsNan ? binary.right : binary.left;
}

function nanComparison(node: Node, checker: CheckerAdapter | undefined): Hit | undefined {
  if (!ts.isBinaryExpression(node) || !nanSides(node, checker)) return;
  return {
    at: node,
    ruleId: 'nan-comparison',
    message: `This comparison with NaN is always ${isNegatedEquality(node.operatorToken.kind) ? 'true' : 'false'}, because NaN is not equal to anything, itself included. Use Number.isNaN(value) to test for it.`,
  };
}

// --- invalid-typeof-comparison ---

function editDistance(first: string, second: string): number {
  let previousRow = Array.from({ length: second.length + 1 }, (_, index) => index);
  for (let row = 1; row <= first.length; row++) {
    const currentRow = [row];
    for (let column = 1; column <= second.length; column++) {
      const substitution = previousRow[column - 1] + (first[row - 1] === second[column - 1] ? 0 : 1);
      currentRow.push(Math.min(substitution, previousRow[column] + 1, currentRow[column - 1] + 1));
    }
    previousRow = currentRow;
  }
  return previousRow[second.length];
}

// The single valid typeof result the literal is a typo of; ties and distant strings have no clear answer.
function closestTypeofName(literal: string): string | undefined {
  const lowered = literal.toLowerCase();
  const near = typeofNames.filter((name) => editDistance(lowered, name) <= maxTypoDistance);
  return near.length === 1 ? near[0] : undefined;
}

function literalComparedToTypeof(typeofSide: Expression, literalSide: Expression): StringLiteralLike | undefined {
  const literal = unwrapExpression(literalSide);
  if (!ts.isTypeOfExpression(unwrapExpression(typeofSide)) || !ts.isStringLiteralLike(literal)) return;
  return typeofNames.includes(literal.text) ? undefined : literal;
}

// `typeof x === 'strng'` either way round, or `case 'strng':` in a `switch (typeof x)`.
function invalidTypeofLiteral(node: Node): StringLiteralLike | undefined {
  if (ts.isCaseClause(node)) return literalComparedToTypeof(node.parent.parent.expression, node.expression);
  if (!ts.isBinaryExpression(node) || !isEqualityOperator(node.operatorToken.kind)) return;
  return literalComparedToTypeof(node.left, node.right) ?? literalComparedToTypeof(node.right, node.left);
}

function invalidTypeofComparison(node: Node): Hit | undefined {
  const literal = invalidTypeofLiteral(node);
  if (!literal) return;
  return {
    at: literal,
    ruleId: 'invalid-typeof-comparison',
    message: `typeof never returns '${literal.text}', so this comparison can never match. Compare with one of ${typeofNames.join(', ')}.`,
  };
}

// --- unreachable-code ---

function containerStatements(node: Node): readonly Statement[] | undefined {
  if (
    ts.isBlock(node) ||
    ts.isModuleBlock(node) ||
    ts.isCaseClause(node) ||
    ts.isDefaultClause(node) ||
    ts.isSourceFile(node)
  )
    return node.statements;
}

function isExit(statement: Statement): boolean {
  return (
    ts.isReturnStatement(statement) ||
    ts.isThrowStatement(statement) ||
    ts.isBreakStatement(statement) ||
    ts.isContinueStatement(statement)
  );
}

function exitWord(statement: Statement): string {
  if (ts.isReturnStatement(statement)) return 'return';
  if (ts.isThrowStatement(statement)) return 'throw';
  return ts.isBreakStatement(statement) ? 'break' : 'continue';
}

function isHoistedOrTypeOnly(statement: Statement): boolean {
  if (ts.isFunctionDeclaration(statement) || ts.isInterfaceDeclaration(statement)) return true;
  if (ts.isTypeAliasDeclaration(statement) || ts.isEmptyStatement(statement)) return true;
  if (!ts.isVariableStatement(statement)) return false;
  const isVar = (statement.declarationList.flags & ts.NodeFlags.BlockScoped) === 0;
  return isVar && statement.declarationList.declarations.every((declaration) => !declaration.initializer);
}

// `case 1: return x; break;` is a common defensive habit that does no harm.
function isCaseClauseBreak(statement: Statement): boolean {
  return (
    ts.isBreakStatement(statement) &&
    !statement.label &&
    (ts.isCaseClause(statement.parent) || ts.isDefaultClause(statement.parent))
  );
}

function unreachableRun(statements: readonly Statement[]): UnreachableRun | undefined {
  const exitIndex = statements.findIndex(isExit);
  if (exitIndex === -1) return;
  const unreachable = statements
    .slice(exitIndex + 1)
    .filter((statement) => !isHoistedOrTypeOnly(statement) && !isCaseClauseBreak(statement));
  return unreachable.length ? { exit: statements[exitIndex], unreachable } : undefined;
}

function unreachableCode(node: Node): Hit | undefined {
  const statements = containerStatements(node);
  const run = statements && unreachableRun(statements);
  if (!run) return;
  return {
    at: run.unreachable[0],
    ruleId: 'unreachable-code',
    message: `This code follows a ${exitWord(run.exit)} in the same block, so it never runs. Delete it, or move it before the ${exitWord(run.exit)}.`,
  };
}

// --- loop-index-past-length ---

// Plain names and property chains only: a call could return a different array each time it is evaluated.
function plainReceiverText(expression: Expression): string | undefined {
  if (ts.isIdentifier(expression) || expression.kind === ts.SyntaxKind.ThisKeyword) return expression.getText();
  if (!ts.isPropertyAccessExpression(expression)) return;
  return plainReceiverText(expression.expression) && expression.getText();
}

function loopIndexName(loop: ForStatement): string | undefined {
  const initializer = loop.initializer;
  if (!initializer || !ts.isVariableDeclarationList(initializer) || initializer.declarations.length !== 1) return;
  const [declaration] = initializer.declarations;
  const start = declaration.initializer;
  if (!ts.isIdentifier(declaration.name) || !start) return;
  // Only a loop that starts at 0 can run one pass past the end; a 1-based `i <= length` loop is valid.
  return ts.isNumericLiteral(start) && start.text === '0' ? declaration.name.text : undefined;
}

function stepsByOne(incrementor: Expression | undefined, index: string): boolean {
  if (!incrementor) return false;
  if (ts.isPostfixUnaryExpression(incrementor) || ts.isPrefixUnaryExpression(incrementor)) {
    return (
      incrementor.operator === ts.SyntaxKind.PlusPlusToken &&
      ts.isIdentifier(incrementor.operand) &&
      incrementor.operand.text === index
    );
  }
  return (
    ts.isBinaryExpression(incrementor) &&
    incrementor.operatorToken.kind === ts.SyntaxKind.PlusEqualsToken &&
    ts.isIdentifier(incrementor.left) &&
    incrementor.left.text === index &&
    ts.isNumericLiteral(incrementor.right) &&
    incrementor.right.text === '1'
  );
}

function isNamed(expression: Expression, name: string): boolean {
  return ts.isIdentifier(expression) && expression.text === name;
}

// The receiver of `items.length` or `items['length']`.
function lengthReceiver(expression: Expression): Expression | undefined {
  const value = unwrapExpression(expression);
  if (!ts.isPropertyAccessExpression(value) && !ts.isElementAccessExpression(value)) return;
  return staticMemberName(value) === 'length' ? unwrapExpression(value.expression) : undefined;
}

function isWriteTarget(node: Node): boolean {
  const parent = node.parent;
  if (ts.isBinaryExpression(parent)) return isAssignmentOperator(parent.operatorToken.kind) && parent.left === node;
  return (
    (ts.isPrefixUnaryExpression(parent) || ts.isPostfixUnaryExpression(parent)) &&
    (parent.operator === ts.SyntaxKind.PlusPlusToken || parent.operator === ts.SyntaxKind.MinusMinusToken)
  );
}

function changesIndex(node: Node, index: string): boolean {
  if (ts.isBinaryExpression(node)) return isAssignmentOperator(node.operatorToken.kind) && isNamed(node.left, index);
  if (!ts.isPrefixUnaryExpression(node) && !ts.isPostfixUnaryExpression(node)) return false;
  return isWriteTarget(node.operand) && isNamed(node.operand, index);
}

// `if (i < arr.length)` inside the body means the author already guards the last pass.
function comparesIndexToLength(node: Node, index: string, receiver: string): boolean {
  if (!ts.isBinaryExpression(node)) return false;
  const isLength = (side: Expression) => lengthReceiver(side)?.getText() === receiver;
  const isIndex = (side: Expression) => isNamed(unwrapExpression(side), index);
  return (isIndex(node.left) && isLength(node.right)) || (isIndex(node.right) && isLength(node.left));
}

function isElementRead(node: Node, receiver: string, index: string): node is ElementAccessExpression {
  return (
    ts.isElementAccessExpression(node) &&
    isNamed(node.argumentExpression, index) &&
    plainReceiverText(node.expression) === receiver &&
    !isWriteTarget(node)
  );
}

function isNullishLiteral(expression: Expression): boolean {
  const value = withoutParentheses(expression);
  return value.kind === ts.SyntaxKind.NullKeyword || isNamed(value, 'undefined');
}

function switchHasUndefinedCase(node: SwitchStatement, checker?: CheckerAdapter): boolean {
  return node.caseBlock.clauses.some((clause) => {
    if (!ts.isCaseClause(clause)) return false;
    const value = withoutParentheses(clause.expression);
    return ts.isIdentifier(value) && isGlobalNamed(value, 'undefined', checker);
  });
}

// Operators that test their left operand for a value: `t ?? fallback`, `t || fallback`, `t && use(t)`.
const absenceTestingOperators = syntaxKindSet(() => [
  ts.SyntaxKind.QuestionQuestionToken,
  ts.SyntaxKind.BarBarToken,
  ts.SyntaxKind.AmpersandAmpersandToken,
]);

// What a loop body does with the element it just read when it expects the read to come back empty: `!t`,
// `t === undefined`, `t == null`, `typeof t === 'undefined'`, `if (t)`, `t?.x`, `t || fallback` or
// `case undefined:`. A loop written as a sentinel pass (`<=` so the last pass sees undefined and flushes) is
// intended.
function testsForAbsence(
  node: Node,
  isElement: (expression: Expression) => boolean,
  checker?: CheckerAdapter,
): boolean {
  const tracked = (expression: Expression) => isElement(withoutParentheses(expression));
  if (ts.isPrefixUnaryExpression(node))
    return node.operator === ts.SyntaxKind.ExclamationToken && tracked(node.operand);
  if (ts.isIfStatement(node) || ts.isWhileStatement(node)) return tracked(node.expression);
  if (ts.isSwitchStatement(node)) return tracked(node.expression) && switchHasUndefinedCase(node, checker);
  if (ts.isConditionalExpression(node)) return tracked(node.condition);
  if (ts.isPropertyAccessExpression(node) || ts.isElementAccessExpression(node))
    return node.questionDotToken !== undefined && tracked(node.expression);
  if (!ts.isBinaryExpression(node)) return false;
  const kind = node.operatorToken.kind;
  if (absenceTestingOperators.has(kind)) return tracked(node.left);
  if (!isEqualityOperator(kind)) return false;
  const typeofName = (side: Expression) => {
    const value = withoutParentheses(side);
    return ts.isTypeOfExpression(value) && tracked(value.expression);
  };
  return (
    (tracked(node.left) && isNullishLiteral(node.right)) ||
    (tracked(node.right) && isNullishLiteral(node.left)) ||
    typeofName(node.left) ||
    typeofName(node.right)
  );
}

// A fallback on one read cannot protect a separate dereference. Only follow straight-line
// expressions here, never the guarded right side of an operator or a conditional branch.
function directlyDereferenced(read: ElementAccessExpression, body: Node): boolean {
  const access = read.parent;
  if (!isAccess(access) || access.expression !== read || access.questionDotToken) return false;
  for (let node: Node = access; node !== body; node = node.parent) {
    if (ts.isCallExpression(node) || isAccess(node)) {
      if (ts.isOptionalChain(node)) return false;
    } else if (
      !ts.isExpressionStatement(node) &&
      !ts.isParenthesizedExpression(node) &&
      !ts.isVariableStatement(node) &&
      !ts.isVariableDeclarationList(node) &&
      !ts.isVariableDeclaration(node)
    )
      return false;
  }
  return true;
}

function canSkipOrChangeRead(node: Node, receiver: string): boolean {
  if (ts.isContinueStatement(node) || ts.isReturnStatement(node) || ts.isThrowStatement(node)) return true;
  // A plain break directly in a case exits the switch, not the loop.
  if (ts.isBreakStatement(node)) return !!node.label || !ts.isCaseOrDefaultClause(node.parent);
  if (isWriteTarget(node))
    return node.getText() === receiver || (isAccess(node) && plainReceiverText(node.expression) === receiver);
  return (
    ts.isCallExpression(node) && isAccess(node.expression) && plainReceiverText(node.expression.expression) === receiver
  );
}

function readPastLengthSite(
  body: Node,
  receiver: string,
  index: string,
  condition: BinaryExpression,
  checker?: CheckerAdapter,
): Node | undefined {
  let reads = false;
  let sentinel = false;
  let maySkipOrMutate = false;
  let dereference: ElementAccessExpression | undefined;
  let disqualified = false;
  // Locals holding the element, as in `const t = tokens[i]`.
  const elementNames = new Set<string>();
  const isElement = (expression: Expression) =>
    isElementRead(expression, receiver, index) || (ts.isIdentifier(expression) && elementNames.has(expression.text));
  walkNodes(
    body,
    (node: Node) => {
      if (ts.isVariableDeclaration(node) && ts.isIdentifier(node.name) && node.initializer) {
        if (isElement(withoutParentheses(node.initializer))) elementNames.add(node.name.text);
      }
      if (changesIndex(node, index) || comparesIndexToLength(node, index, receiver)) {
        disqualified = true;
        return true;
      }
      if (testsForAbsence(node, isElement, checker)) sentinel = true;
      if (canSkipOrChangeRead(node, receiver)) maySkipOrMutate = true;
      if (!isElementRead(node, receiver, index)) return;
      reads = true;
      if (!maySkipOrMutate && !dereference && directlyDereferenced(node, body)) dereference = node;
    },
    ts.isFunctionLike,
  );
  if (!reads || disqualified) return;
  return sentinel ? dereference : condition;
}

// The bound of `i <= bound` or `bound >= i`.
function inclusiveUpperBound(condition: BinaryExpression, index: string): Expression | undefined {
  const kind = condition.operatorToken.kind;
  const left = unwrapExpression(condition.left);
  const right = unwrapExpression(condition.right);
  if (kind === ts.SyntaxKind.LessThanEqualsToken && isNamed(left, index)) return right;
  if (kind === ts.SyntaxKind.GreaterThanEqualsToken && isNamed(right, index)) return left;
}

// A fresh block-local array cannot escape before the first indexed read. Limit this to
// a linear body so nothing can mutate the array or skip the break before another pass.
function readsOnceFromFreshArray(loop: ForStatement, receiver: string, index: string): boolean {
  if (!ts.isBlock(loop.parent) || !ts.isBlock(loop.statement)) return false;
  const [declarationStatement, firstLoop] = loop.parent.statements;
  if (firstLoop !== loop || !declarationStatement || !ts.isVariableStatement(declarationStatement)) return false;
  const { declarationList } = declarationStatement;
  const [declaration] = declarationList.declarations;
  if (!(declarationList.flags & ts.NodeFlags.Const) || declarationList.declarations.length !== 1) return false;
  if (!ts.isIdentifier(declaration.name) || declaration.name.text !== receiver || !declaration.initializer)
    return false;
  const array = declaration.initializer;
  if (!ts.isArrayLiteralExpression(array) || !array.elements.length || !array.elements.every(ts.isLiteralExpression))
    return false;
  const { initializer } = loop;
  if (!initializer || !ts.isVariableDeclarationList(initializer) || !(initializer.flags & ts.NodeFlags.Let))
    return false;
  const [readStatement, exitStatement] = loop.statement.statements;
  if (loop.statement.statements.length !== 2 || !ts.isExpressionStatement(readStatement)) return false;
  if (!ts.isBreakStatement(exitStatement) || exitStatement.label) return false;
  const call = readStatement.expression;
  if (!ts.isCallExpression(call) || !ts.isIdentifier(call.expression) || call.arguments.length !== 1) return false;
  return isElementRead(call.arguments[0], receiver, index);
}

function loopIndexPastLength(node: Node, checker?: CheckerAdapter): Hit | undefined {
  if (!ts.isForStatement(node)) return;
  const index = loopIndexName(node);
  const condition = unwrapExpression(node.condition);
  if (!index || !condition || !ts.isBinaryExpression(condition)) return;
  const bound = inclusiveUpperBound(condition, index);
  const lengthOf = bound && lengthReceiver(bound);
  const receiver = lengthOf && plainReceiverText(lengthOf);
  if (!receiver || !stepsByOne(node.incrementor, index)) return;
  const site = readPastLengthSite(node.statement, receiver, index, condition, checker);
  if (!site || readsOnceFromFreshArray(node, receiver, index)) return;
  // Keep the intentional final pass. The bound fix only applies to a finding on the condition.
  if (site !== condition)
    return {
      at: site,
      ruleId: 'loop-index-past-length',
      message: `This read dereferences ${receiver}[${index}] when ${index} reaches ${receiver}.length. Guard this read before accessing a property on the final pass.`,
    };
  const isReversed = condition.operatorToken.kind === ts.SyntaxKind.GreaterThanEqualsToken;
  const boundText = isReversed ? `${receiver}.length >= ${index}` : `${index} <= ${receiver}.length`;
  const strictOperator = isReversed ? '>' : '<';
  return {
    at: condition,
    ruleId: 'loop-index-past-length',
    message: `This loop runs while ${boundText}, so it can read ${receiver}[${index}] past the end and get undefined. Use ${strictOperator} to stop before length.`,
  };
}

// Fixture sources hold deliberately odd code as sample input.
const fixtureFolder = /(?:^|\/)(?:__fixtures__|fixtures?)\//i;

function checkSuspiciousLogic(
  sourceFile: SourceFile,
  file: string,
  options: CompilerOptions,
  checker?: CheckerAdapter,
): Finding[] {
  if (isIgnoredSource(sourceFile, file)) return [];
  const detectors: ((node: Node) => Hit | undefined)[] = [
    assignmentInCondition,
    (node) => loopIndexPastLength(node, checker),
  ];
  // The compiler already reports these in checked files, so only unchecked JavaScript is left to us.
  if (isUncheckedJavascript(sourceFile, file, options))
    detectors.push((node) => nanComparison(node, checker), invalidTypeofComparison);
  if (options.allowUnreachableCode !== false && !fixtureFolder.test(normalizeSlashes(file)))
    detectors.push(unreachableCode);
  const findings: Finding[] = [];
  walkNodes(sourceFile, (node: Node) => {
    for (const detect of detectors) {
      const hit = detect(node);
      if (!hit) continue;
      const position = sourceFile.getLineAndCharacterOfPosition(hit.at.getStart(sourceFile));
      findings.push({
        file,
        line: position.line + 1,
        column: position.character + 1,
        ruleId: hit.ruleId,
        message: hit.message,
      });
    }
  });
  return findings;
}

export {
  checkSuspiciousLogic,
  closestTypeofName,
  containerStatements,
  loopIndexPastLength,
  nanComparedOperand,
  unreachableRun,
};
