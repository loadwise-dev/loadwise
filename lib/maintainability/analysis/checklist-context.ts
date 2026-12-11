import ts from 'typescript';
import { introducesBinding } from '../architecture/architecture.js';
import { walkNodes } from './walk.js';
import { hasBitMask } from '../../shared/analysis/ast-helpers.js';
import type {
  ArrowFunction,
  Block,
  ConciseBody,
  Expression,
  ObjectLiteralExpression,
  SourceFile,
  Statement,
  VariableDeclaration,
} from 'typescript';

const comparisons = new Set([
  ts.SyntaxKind.QuestionQuestionToken,
  ts.SyntaxKind.AmpersandAmpersandToken,
  ts.SyntaxKind.BarBarToken,
  ts.SyntaxKind.EqualsEqualsEqualsToken,
  ts.SyntaxKind.ExclamationEqualsEqualsToken,
  ts.SyntaxKind.GreaterThanToken,
  ts.SyntaxKind.LessThanToken,
  ts.SyntaxKind.GreaterThanEqualsToken,
  ts.SyntaxKind.LessThanEqualsToken,
]);

function simpleRead(expression: Expression): boolean {
  const node = ts.skipOuterExpressions(expression);
  if (ts.isPropertyAccessExpression(node)) return simpleRead(node.expression);
  if (ts.isBinaryExpression(node)) {
    return comparisons.has(node.operatorToken.kind) && simpleRead(node.left) && simpleRead(node.right);
  }
  return (
    ts.isIdentifier(node) ||
    ts.isStringLiteralLike(node) ||
    ts.isNumericLiteral(node) ||
    (ts.isArrayLiteralExpression(node) && node.elements.length === 0)
  );
}

function optionalItem(expression: Expression) {
  if (!ts.isSpreadElement(expression)) return;
  const choice = ts.skipOuterExpressions(expression.expression);
  if (!ts.isConditionalExpression(choice)) return;
  const whenTrue = ts.skipOuterExpressions(choice.whenTrue),
    whenFalse = ts.skipOuterExpressions(choice.whenFalse);
  if (!ts.isArrayLiteralExpression(whenTrue) || !ts.isArrayLiteralExpression(whenFalse)) return;
  const values = whenTrue.elements.length ? whenTrue.elements : whenFalse.elements;
  if (whenTrue.elements.length + whenFalse.elements.length === 1) return { choice, value: values[0] };
}

function checklistContext(body: ConciseBody, score: number, threshold: number): string | undefined {
  if (!ts.isBlock(body) || body.statements.length !== 1) return;
  const statement = body.statements[0];
  const returns: Statement[] = [];
  if (ts.isSwitchStatement(statement) && ts.isIdentifier(statement.expression)) {
    for (const clause of statement.caseBlock.clauses) {
      if (
        ts.isCaseClause(clause) &&
        !ts.isStringLiteralLike(clause.expression) &&
        !ts.isNumericLiteral(clause.expression)
      )
        return;
      if (clause.statements.length !== 1) return;
      returns.push(clause.statements[0]);
    }
  } else returns.push(statement);
  let reads = 0;
  for (const result of returns) {
    if (!ts.isReturnStatement(result) || !result.expression || !ts.isArrayLiteralExpression(result.expression)) return;
    for (const element of result.expression.elements) {
      const optional = optionalItem(element);
      if (!optional || !ts.isStringLiteralLike(optional.value)) return;
      if (simpleRead(optional.choice.condition)) reads++;
    }
  }
  // Opaque predicates keep their full score. Never hide a function whose remaining decisions reach
  // the threshold.
  if (reads >= threshold - 1 && score - reads < threshold && reads * 2 > score) {
    return 'Most decisions select optional literal messages using simple field checks in a flat checklist.';
  }
}

function hookImport(sourceFile: SourceFile, moduleName: string, exportedName: string): string | undefined {
  for (const statement of sourceFile.statements) {
    if (!ts.isImportDeclaration(statement) || !ts.isStringLiteral(statement.moduleSpecifier)) continue;
    const { importClause } = statement;
    const bindings = importClause?.namedBindings;
    if (
      statement.moduleSpecifier.text !== moduleName ||
      importClause?.isTypeOnly ||
      !bindings ||
      !ts.isNamedImports(bindings)
    )
      continue;
    const item = bindings.elements.find(
      (binding) => !binding.isTypeOnly && (binding.propertyName ?? binding.name).text === exportedName,
    );
    if (item) return item.name.text;
  }
}

function translationFromDeclaration({ name, initializer }: VariableDeclaration, hookName: string): string | undefined {
  if (
    !ts.isObjectBindingPattern(name) ||
    !initializer ||
    !ts.isCallExpression(initializer) ||
    !ts.isIdentifier(initializer.expression) ||
    initializer.expression.text !== hookName
  )
    return;
  for (const binding of name.elements) {
    const key = binding.propertyName ?? binding.name;
    if (
      ts.isIdentifier(binding.name) &&
      !binding.initializer &&
      !binding.dotDotDotToken &&
      ts.isIdentifier(key) &&
      key.text === 't'
    )
      return binding.name.text;
  }
}

function translationBindingBefore(block: Block, stopAt: Statement, hookName: string): string | undefined {
  for (const statement of block.statements) {
    if (statement === stopAt) return;
    if (
      !ts.isVariableStatement(statement) ||
      !hasBitMask(statement.declarationList.flags, ts.NodeFlags.Const, ts.NodeFlags.Const)
    )
      continue;
    for (const declaration of statement.declarationList.declarations) {
      const translator = translationFromDeclaration(declaration, hookName);
      if (translator) return translator;
    }
  }
}

// This shape keeps lexical provenance local: the callback and translation binding are
// inside a single module-level function, with no intervening function or variable binding.
function enclosingTranslator(callback: ArrowFunction): string | undefined {
  const memo = callback.parent;
  if (!ts.isCallExpression(memo) || !ts.isIdentifier(memo.expression) || memo.arguments[0] !== callback) return;
  const statement = memo.parent;
  if (!ts.isReturnStatement(statement) || !ts.isBlock(statement.parent)) return;
  const block = statement.parent;
  const owner = block.parent;
  if (!ts.isFunctionDeclaration(owner) && !ts.isFunctionExpression(owner) && !ts.isArrowFunction(owner)) return;
  const parent = owner.parent;
  const declarationStatement = ts.isVariableDeclaration(parent) ? parent.parent.parent : undefined;
  if (
    !ts.isSourceFile(parent) &&
    !(
      declarationStatement &&
      ts.isVariableStatement(declarationStatement) &&
      ts.isSourceFile(declarationStatement.parent)
    )
  )
    return;
  const sourceFile = owner.getSourceFile();
  const memoName = hookImport(sourceFile, 'react', 'useMemo');
  const translationName = hookImport(sourceFile, 'react-i18next', 'useTranslation');
  if (memoName !== memo.expression.text || !translationName) return;

  let shadowed = false;
  walkNodes(owner, (node) => {
    if (!ts.isIdentifier(node) || (node.text !== memoName && node.text !== translationName)) return;
    if (introducesBinding(node) || ts.isEnumDeclaration(node.parent) || ts.isModuleDeclaration(node.parent))
      shadowed = true;
  });
  if (shadowed) return;
  return translationBindingBefore(block, statement, translationName);
}

function permissionFlags(expression: Expression): boolean {
  const pending = [expression];
  for (let operand = pending.pop(); operand; operand = pending.pop()) {
    const node = ts.skipOuterExpressions(operand);
    if (ts.isIdentifier(node)) continue;
    if (!ts.isBinaryExpression(node) || node.operatorToken.kind !== ts.SyntaxKind.AmpersandAmpersandToken) return false;
    pending.push(node.right, node.left);
  }
  return true;
}

function field(row: ObjectLiteralExpression, name: string): Expression | undefined {
  for (const property of row.properties) {
    if (ts.isPropertyAssignment(property) && ts.isIdentifier(property.name) && property.name.text === name)
      return property.initializer;
  }
}

function staticRoute(value: Expression, translator: string): boolean {
  if (!ts.isObjectLiteralExpression(value) || value.properties.length !== 2) return false;
  const to = field(value, 'to');
  const label = field(value, 'label');
  if (!to || !ts.isStringLiteralLike(to) || !to.text.startsWith('/') || !label) return false;
  return (
    ts.isStringLiteralLike(label) ||
    (ts.isCallExpression(label) &&
      ts.isIdentifier(label.expression) &&
      label.expression.text === translator &&
      label.arguments.length > 0 &&
      label.arguments.every(ts.isStringLiteralLike))
  );
}

function routeTableContext(body: ConciseBody, score: number): string | undefined {
  if (!ts.isArrayLiteralExpression(body) || body.elements.length !== score - 1 || body.elements.length === 0) return;
  const callback = body.parent;
  if (!ts.isArrowFunction(callback) || callback.parameters.length !== 0) return;
  const translator = enclosingTranslator(callback);
  if (!translator) return;
  for (const element of body.elements) {
    const optional = optionalItem(element);
    if (!optional || !permissionFlags(optional.choice.condition) || !staticRoute(optional.value, translator)) return;
  }
  return 'This memoized table uses permission flags to include static routes, with labels from a translation hook.';
}

export { checklistContext, routeTableContext };
