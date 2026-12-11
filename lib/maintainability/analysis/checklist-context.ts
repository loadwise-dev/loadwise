import ts from 'typescript';
import { introducesBinding } from '../architecture/architecture.js';
import { walkNodes } from './walk.js';
import { hasBitMask } from '../../shared/analysis/ast-helpers.js';
import type {
  ArrowFunction,
  Block,
  CallExpression,
  ConciseBody,
  Expression,
  ObjectLiteralExpression,
  SourceFile,
  Statement,
  VariableDeclaration,
} from 'typescript';

const fileHooks = new WeakMap<SourceFile, { memo?: string; translation?: string; functions: Set<string> }>();
const ownerFacts = new WeakMap<
  Block,
  { bindings: Set<string>; functions: Set<string>; translator?: { name: string; position: number } }
>();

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

function translationBinding(block: Block, hookName: string): { name: string; position: number } | undefined {
  for (const statement of block.statements) {
    if (
      !ts.isVariableStatement(statement) ||
      !hasBitMask(statement.declarationList.flags, ts.NodeFlags.Const, ts.NodeFlags.Const)
    )
      continue;
    for (const declaration of statement.declarationList.declarations) {
      const translator = translationFromDeclaration(declaration, hookName);
      if (translator) return { name: translator, position: statement.pos };
    }
  }
}

function enclosingMemoStatement(memo: CallExpression): Statement | undefined {
  const parent = memo.parent;
  if (ts.isReturnStatement(parent)) return parent;
  if (!ts.isVariableDeclaration(parent) || !ts.isIdentifier(parent.name)) return;
  const declarations = parent.parent;
  if (
    !ts.isVariableDeclarationList(declarations) ||
    declarations.declarations.length !== 1 ||
    !hasBitMask(declarations.flags, ts.NodeFlags.Const, ts.NodeFlags.Const)
  )
    return;
  const statement = declarations.parent;
  if (!ts.isVariableStatement(statement) || !ts.isBlock(statement.parent)) return;
  const statements = statement.parent.statements;
  if (statements.at(-2) !== statement) return;
  const next = statements.at(-1);
  if (
    next &&
    ts.isReturnStatement(next) &&
    next.expression &&
    ts.isIdentifier(next.expression) &&
    next.expression.text === parent.name.text
  )
    return statement;
}

function callableBinding(node: ts.Identifier): boolean {
  const parent = node.parent;
  if (ts.isFunctionDeclaration(parent) || ts.isFunctionExpression(parent)) return true;
  if (!ts.isVariableDeclaration(parent) && !ts.isParameter(parent)) return false;
  if (
    parent.type &&
    (ts.isFunctionTypeNode(parent.type) ||
      (ts.isTypeLiteralNode(parent.type) && parent.type.members.some(ts.isCallSignatureDeclaration)))
  )
    return true;
  const value = parent.initializer && ts.skipOuterExpressions(parent.initializer);
  return value !== undefined && (ts.isArrowFunction(value) || ts.isFunctionExpression(value));
}

function factsForOwner(block: Block, translation: string) {
  const cached = ownerFacts.get(block);
  if (cached) return cached;
  const bindings = new Set<string>();
  const functions = new Set<string>();
  walkNodes(block.parent, (node) => {
    if (!ts.isIdentifier(node)) return;
    if (introducesBinding(node) || ts.isEnumDeclaration(node.parent) || ts.isModuleDeclaration(node.parent))
      bindings.add(node.text);
    if (callableBinding(node) && introducesBinding(node)) functions.add(node.text);
  });
  const facts = { bindings, functions, translator: translationBinding(block, translation) };
  ownerFacts.set(block, facts);
  return facts;
}

function hooksForFile(sourceFile: SourceFile) {
  const cached = fileHooks.get(sourceFile);
  if (cached) return cached;
  const functions = new Set<string>();
  for (const statement of sourceFile.statements) {
    if (ts.isFunctionDeclaration(statement) && statement.name) functions.add(statement.name.text);
    if (!ts.isVariableStatement(statement)) continue;
    for (const declaration of statement.declarationList.declarations) {
      if (ts.isIdentifier(declaration.name) && callableBinding(declaration.name)) functions.add(declaration.name.text);
    }
  }
  const hooks = {
    memo: hookImport(sourceFile, 'react', 'useMemo'),
    translation: hookImport(sourceFile, 'react-i18next', 'useTranslation'),
    functions,
  };
  fileHooks.set(sourceFile, hooks);
  return hooks;
}

// This shape keeps lexical provenance local: the callback and translation binding are
// inside a single module-level function, with no intervening function or variable binding.
function enclosingTranslator(callback: ArrowFunction) {
  const memo = callback.parent;
  if (!ts.isCallExpression(memo) || !ts.isIdentifier(memo.expression) || memo.arguments[0] !== callback) return;
  const statement = enclosingMemoStatement(memo);
  if (!statement || !ts.isBlock(statement.parent)) return;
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
  const hooks = hooksForFile(owner.getSourceFile());
  if (hooks.memo !== memo.expression.text || !hooks.translation) return;
  const { bindings, functions, translator } = factsForOwner(block, hooks.translation);
  if (
    bindings.has(hooks.memo) ||
    bindings.has(hooks.translation) ||
    !translator ||
    translator.position >= statement.pos
  )
    return;
  const deps = memo.arguments[1];
  if (!deps || !ts.isArrayLiteralExpression(deps)) return;
  const dependencies = new Set(deps.elements.filter(ts.isIdentifier).map((item) => item.text));
  const isFunction = (name: string) => functions.has(name) || (!bindings.has(name) && hooks.functions.has(name));
  if (dependencies.has(translator.name)) return { dependencies, isFunction, translator: translator.name };
}

function permissionFlags(
  expression: Expression,
  dependencies: Set<string>,
  isFunction: (name: string) => boolean,
): boolean {
  const pending = [expression];
  for (let operand = pending.pop(); operand; operand = pending.pop()) {
    const node = ts.skipOuterExpressions(operand);
    if (ts.isIdentifier(node)) {
      if (!dependencies.has(node.text) || isFunction(node.text)) return false;
      continue;
    }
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

function staticRoute(value: Expression, translator: string): 'literal' | 'translated' | undefined {
  if (!ts.isObjectLiteralExpression(value) || value.properties.length !== 2) return;
  const to = field(value, 'to');
  const label = field(value, 'label');
  if (!to || !ts.isStringLiteralLike(to) || !to.text.startsWith('/') || !label) return;
  if (ts.isStringLiteralLike(label)) return 'literal';
  if (
    ts.isCallExpression(label) &&
    ts.isIdentifier(label.expression) &&
    label.expression.text === translator &&
    label.arguments.length > 0 &&
    label.arguments.every(ts.isStringLiteralLike)
  )
    return 'translated';
}

function routeTableContext(body: ConciseBody, score: number): string | undefined {
  if (!ts.isArrayLiteralExpression(body) || body.elements.length !== score - 1 || body.elements.length === 0) return;
  const callback = body.parent;
  if (!ts.isArrowFunction(callback) || callback.parameters.length !== 0) return;
  const context = enclosingTranslator(callback);
  if (!context) return;
  let hasTranslation = false;
  for (const element of body.elements) {
    const optional = optionalItem(element);
    if (!optional || !permissionFlags(optional.choice.condition, context.dependencies, context.isFunction)) return;
    const route = staticRoute(optional.value, context.translator);
    if (!route) return;
    if (route === 'translated') hasTranslation = true;
  }
  if (hasTranslation)
    return 'This memoized table includes static routes conditionally, with labels from a translation hook.';
}

export { checklistContext, routeTableContext };
