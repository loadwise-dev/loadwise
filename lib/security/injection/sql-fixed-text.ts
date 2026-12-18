// Decides whether the runtime parts of SQL text are provably fixed: constant fragments, placeholder lists,
// escaped values, allowlisted identifiers and literal loop elements. The SQL-text rules in `sql.ts` report
// only the parts left unresolved here.
import { ts, isDefaultLibrary } from '../../shared/analysis/compiler.js';
import { analyzeFragment } from '../../performance/datastores/pg-fragments.js';
import { operandsOf, isFixedMapLookup, isValidatedIdentifier } from '../pg-identifier-guards.js';
import { isPrunedType } from '../taint/sanitizers.js';
import { assignmentsTo } from '../taint/guards.js';
import { methodName, createdBy } from './shared.js';
import { isMysqlEscape } from './mysql-clients.js';
import type { BinaryExpression, CallExpression, Expression, Identifier, Node, PropertyDeclaration } from 'typescript';
import type {
  CheckerAdapter,
  LibraryCall,
  RuleContext,
  SecurityRuleContext,
  SymbolAdapter,
} from '../../shared/types.js';

type PlaceholderContext = Pick<RuleContext, 'checker'> & {
  libraryCall?: SecurityRuleContext['libraryCall'];
};

const maxVariableDepth = 4;
// Private fields whose writes are being checked, so `this.x = this.x + 'a'` does not recurse
// forever.
const fieldsInProgress = new Set<SymbolAdapter>();
const sequelizeModules = new Set(['sequelize', 'sequelize-typescript']);

function hasModule(modules: ReadonlySet<string>, module: string | undefined) {
  return module !== undefined && modules.has(module);
}

function isAssembled(node: Node) {
  return (
    ts.isTemplateExpression(node) ||
    (ts.isBinaryExpression(node) && node.operatorToken.kind === ts.SyntaxKind.PlusToken)
  );
}

function isFixedPart(part: Expression, call: CallExpression, context: PlaceholderContext): boolean {
  const { checker } = context;
  if (analyzeFragment(part, checker) !== undefined || isPrunedType(part, checker)) return true;
  if (isPlaceholderList(part, call, context) || isSequelizeEscape(part, context) || isMysqlEscape(part, context))
    return true;
  if (ts.isIdentifier(part) && isLiteralLoopElement(part, checker)) return true;
  if (isFixedPrivateField(part, call, context) || isFixedMapLookup(part, checker)) return true;
  return ts.isIdentifier(part) && isValidatedIdentifier(part, call, checker);
}

// Fixed text, or text assembled only from fixed parts.
function isFixedText(value: Expression, call: CallExpression, context: PlaceholderContext, depth: number) {
  return isFixedPart(value, call, context) || unresolvedParts(value, call, context, depth + 1)?.length === 0;
}

function isFixedPlaceholderCallback(
  callbackNode: Expression,
  call: CallExpression,
  context: PlaceholderContext,
): boolean {
  const callback = ts.skipOuterExpressions(callbackNode);
  if (!(ts.isArrowFunction(callback) || ts.isFunctionExpression(callback))) return false;
  const body = ts.isBlock(callback.body)
    ? callback.body.statements.length === 1 && ts.isReturnStatement(callback.body.statements[0])
      ? callback.body.statements[0].expression
      : undefined
    : callback.body;
  if (!body) return false;
  const [element] = callback.parameters;
  if (element && !(ts.isIdentifier(element.name) && !isNameUsedIn(element.name, body))) return false;
  if (isFixedPart(body, call, context)) return true;
  // The second parameter is the element's index, a number even when the array is typed `any`.
  const index = callback.parameters[1];
  const isIndex = (part: Expression) =>
    !!index && ts.isIdentifier(part) && context.checker.getSymbolAtLocation(part)?.valueDeclaration === index;
  return unresolvedParts(body, call, context, maxVariableDepth - 1)?.every(isIndex) ?? false;
}

// `ids.map(() => '?').join(', ')`, `Array(n).fill('?').join(', ')`,
// `Array.from({ length: n }, () => '?').join(', ')`, or `ids.map((_, i) => '$' + (i + 1))`:
// one placeholder per value, built without reading dynamic element values.
function isPlaceholderList(node: Expression, call: CallExpression, context: PlaceholderContext) {
  let list = ts.skipOuterExpressions(node);
  if (ts.isCallExpression(list) && methodName(list) === 'join') {
    const [separator] = list.arguments;
    if (separator && !isFixedPart(separator, call, context)) return false;
    const joined = receiverOf(list);
    if (!joined) return false;
    list = ts.skipOuterExpressions(joined);
  }
  if (!ts.isCallExpression(list)) return false;
  const method = methodName(list);
  if ((method === 'fill' || method === 'map') && !isBuiltInArrayReceiver(list, context)) return false;
  if (method === 'fill' && list.arguments.length === 1) {
    return isFixedPart(list.arguments[0], call, context);
  }
  if (method === 'from' && list.arguments.length === 2) {
    const receiver = receiverOf(list);
    const root = receiver && ts.skipOuterExpressions(receiver);
    if (root && ts.isIdentifier(root) && root.text === 'Array' && isBuiltInArrayFrom(list, root, context)) {
      return isFixedPlaceholderCallback(list.arguments[1], call, context);
    }
  }
  if (method !== 'map' || list.arguments.length !== 1) return false;
  return isFixedPlaceholderCallback(list.arguments[0], call, context);
}

// A custom `map` or `fill` can return runtime text without calling its callback, so a method the
// project or a package declares loses the placeholder-list exemption; the language's own array
// methods and an unresolved call (plain JavaScript, loose request types) keep it.
function isBuiltInArrayReceiver(list: CallExpression, context: PlaceholderContext) {
  const callee = ts.skipOuterExpressions(list.expression);
  if (!ts.isPropertyAccessExpression(callee)) return false;
  const method = context.checker.getSymbolAtLocation(callee.name);
  return !method?.declarations?.some((declaration) => !isDefaultLibrary(context.checker, declaration.getSourceFile()));
}

// A project-declared `Array` or `from` can return runtime text without calling its callback.
function isBuiltInArrayFrom(list: CallExpression, array: Identifier, context: PlaceholderContext) {
  const isProjectDeclared = (symbol: ReturnType<PlaceholderContext['checker']['getSymbolAtLocation']>) =>
    symbol?.declarations?.some((declaration) => !declaration.getSourceFile().isDeclarationFile);
  return !isProjectDeclared(context.checker.getSymbolAtLocation(array)) && isBuiltInArrayReceiver(list, context);
}

// Any identifier with the same text counts as a use, shadowed or not, so the answer errs towards
// "used".
function isNameUsedIn(name: Identifier, body: Node) {
  return Boolean(
    (function visit(node: Node): boolean | undefined {
      return (ts.isIdentifier(node) && node.text === name.text) || ts.forEachChild(node, visit);
    })(body),
  );
}

// `sequelize.escape(value)` quotes the value as an SQL literal.
function isSequelizeEscape(node: Expression, context: PlaceholderContext) {
  if (!context.libraryCall) return false;
  const escape = ts.skipOuterExpressions(node);
  return (
    ts.isCallExpression(escape) &&
    methodName(escape) === 'escape' &&
    isSequelizeInstance(receiverOf(escape), context.libraryCall(escape), context)
  );
}

// An array literal of string and number literals, or of tuples of them.
function isLiteralArray(node: Node | undefined): boolean {
  const array = node && ts.skipOuterExpressions(node);
  return (
    !!array &&
    ts.isArrayLiteralExpression(array) &&
    array.elements.every((element) => {
      const value = ts.skipOuterExpressions(element);
      return ts.isStringLiteralLike(value) || ts.isNumericLiteral(value) || isLiteralArray(value);
    })
  );
}

// The array a `for...of` iterates: an array literal, a `const` bound to one, or a `readonly` field
// initialised with one.
function iteratedArray(expression: Expression, checker: CheckerAdapter): Expression | undefined {
  const iterated = ts.skipOuterExpressions(expression);
  if (ts.isArrayLiteralExpression(iterated)) return iterated;
  const isField = ts.isPropertyAccessExpression(iterated) && iterated.expression.kind === ts.SyntaxKind.ThisKeyword;
  if (!ts.isIdentifier(iterated) && !isField) return;
  const declaration = checker.getSymbolAtLocation(isField ? iterated.name : iterated)?.valueDeclaration;
  if (!declaration) return;
  const symbol = checker.getSymbolAtLocation(isField ? iterated.name : iterated);
  if (ts.isVariableDeclaration(declaration) && declaration.parent.flags & ts.NodeFlags.Const)
    return symbol && hasElementWrites(declaration, symbol, checker) ? undefined : declaration.initializer;
  if (!ts.isPropertyDeclaration(declaration)) return;
  const readonly = declaration.modifiers?.some((modifier) => modifier.kind === ts.SyntaxKind.ReadonlyKeyword);
  if (!readonly || (symbol && hasElementWrites(declaration, symbol, checker))) return;
  return declaration.initializer;
}

// The methods that can put a new value into the array; `pop`, `sort` and the like only remove or
// reorder its literal elements.
const arrayMutatingMethods = new Set(['push', 'unshift', 'splice', 'fill']);

function mutatingMethodName(access: Node): string | undefined {
  if (ts.isPropertyAccessExpression(access)) return access.name.text;
  if (!ts.isElementAccessExpression(access)) return;
  const key = ts.skipOuterExpressions(access.argumentExpression);
  return ts.isStringLiteralLike(key) ? key.text : undefined;
}

// `const` and `readonly` only pin the binding: `TABLES[0] = x`, `TABLES.push(x)` or
// `TABLES['push'](x)` still changes the elements, as does a write through `const alias = TABLES`, so
// an alias counts as a write. Passing the array to another function is not tracked.
function hasElementWrites(declaration: Node, symbol: SymbolAdapter, checker: CheckerAdapter) {
  const refersToSymbol = (node: Expression) => {
    const target = ts.skipOuterExpressions(node);
    const named =
      ts.isPropertyAccessExpression(target) && target.expression.kind === ts.SyntaxKind.ThisKeyword
        ? target.name
        : target;
    return checker.getSymbolAtLocation(named) === symbol;
  };
  return Boolean(
    (function visit(node: Node): boolean | undefined {
      if (ts.isElementAccessExpression(node) && ts.isAssignmentTarget(node) && refersToSymbol(node.expression))
        return true;
      const method = mutatingMethodName(node);
      if (
        (ts.isPropertyAccessExpression(node) || ts.isElementAccessExpression(node)) &&
        method !== undefined &&
        arrayMutatingMethods.has(method) &&
        refersToSymbol(node.expression)
      )
        return true;
      if (isAliasing(node) && refersToSymbol(node)) return true;
      return ts.forEachChild(node, visit);
    })(declaration.getSourceFile()),
  );
}

// `const alias = value` or `alias = value`: the value gets a second name that can be mutated.
function isAliasing(node: Node): node is Expression {
  if (!(ts.isIdentifier(node) || ts.isPropertyAccessExpression(node))) return false;
  // `const alias = (TABLES)` and `TABLES as string[]` still alias the array.
  let aliased: Node = node;
  while (aliased.parent && isTransparentWrapper(aliased.parent)) aliased = aliased.parent;
  const parent = aliased.parent;
  if (!parent) return false;
  if (ts.isVariableDeclaration(parent)) return parent.initializer === aliased;
  return (
    ts.isBinaryExpression(parent) && parent.operatorToken.kind === ts.SyntaxKind.EqualsToken && parent.right === aliased
  );
}

function isTransparentWrapper(node: Node) {
  return (
    ts.isParenthesizedExpression(node) ||
    ts.isAsExpression(node) ||
    ts.isSatisfiesExpression(node) ||
    ts.isNonNullExpression(node) ||
    ts.isTypeAssertionExpression(node)
  );
}

// `for (const table of ['a', 'b'])` and `for (const [table, policy] of POLICIES)`: each value is a
// literal.
function isLiteralLoopElement(identifier: Identifier, checker: CheckerAdapter) {
  let declaration = checker.getSymbolAtLocation(identifier)?.valueDeclaration;
  while (declaration && ts.isBindingElement(declaration)) declaration = declaration.parent.parent;
  if (!declaration || !ts.isVariableDeclaration(declaration) || !(declaration.parent.flags & ts.NodeFlags.Const))
    return false;
  const loop = declaration.parent.parent;
  return ts.isForOfStatement(loop) && isLiteralArray(iteratedArray(loop.expression, checker));
}

// `this.table` for a private field whose initializer and every `=` or `+=` in its class are fixed
// text. Any other write (`++`, destructuring) leaves it unresolved.
function isFixedPrivateField(node: Expression, call: CallExpression, context: PlaceholderContext) {
  const access = ts.skipOuterExpressions(node);
  if (!ts.isPropertyAccessExpression(access) || access.expression.kind !== ts.SyntaxKind.ThisKeyword) return false;
  const { checker } = context;
  const symbol = checker.getSymbolAtLocation(access.name);
  const declaration = symbol?.valueDeclaration;
  if (!declaration || !ts.isPropertyDeclaration(declaration)) return false;
  const isPrivate =
    ts.isPrivateIdentifier(declaration.name) ||
    declaration.modifiers?.some((modifier) => modifier.kind === ts.SyntaxKind.PrivateKeyword);
  if (!symbol || !isPrivate || fieldsInProgress.has(symbol)) return false;
  fieldsInProgress.add(symbol);
  try {
    return fieldValuesAreFixed(declaration, symbol, call, context);
  } finally {
    fieldsInProgress.delete(symbol);
  }
}

function fieldValuesAreFixed(
  declaration: PropertyDeclaration,
  symbol: SymbolAdapter,
  call: CallExpression,
  context: PlaceholderContext,
) {
  const { checker } = context;
  const values: Expression[] = declaration.initializer ? [declaration.initializer] : [];
  let otherWrite = false;
  (function visit(child: Node): void {
    if (ts.isPropertyAccessExpression(child) && checker.getSymbolAtLocation(child.name) === symbol) {
      if (ts.isAssignmentTarget(child)) {
        const assignment = child.parent;
        if (ts.isBinaryExpression(assignment) && assignment.left === child && isPlainOrAppend(assignment))
          values.push(assignment.right);
        else otherWrite = true;
      }
    }
    // `this['table'] = x` writes the field without a property access; a computed key may name any field.
    if (ts.isElementAccessExpression(child) && child.expression.kind === ts.SyntaxKind.ThisKeyword) {
      const key = child.argumentExpression;
      const namesOtherField = ts.isStringLiteralLike(key) && key.text !== symbol.name;
      // A computed key cannot name an ECMAScript `#private` field.
      const canWriteField = !ts.isPrivateIdentifier(declaration.name) && !namesOtherField;
      if (ts.isAssignmentTarget(child) && canWriteField) otherWrite = true;
    }
    ts.forEachChild(child, visit);
  })(declaration.parent);
  return !otherWrite && values.length > 0 && values.every((value) => isFixedText(value, call, context, 0));
}

function isPlainOrAppend(assignment: BinaryExpression) {
  const kind = assignment.operatorToken.kind;
  return kind === ts.SyntaxKind.EqualsToken || kind === ts.SyntaxKind.PlusEqualsToken;
}

// Every value a local variable can hold: its initializer and, for `let` and `var`, each `=` and
// `+=` in its scope.
function localValues(identifier: Identifier, checker: CheckerAdapter): Expression[] | undefined {
  const declaration = checker.getSymbolAtLocation(identifier)?.valueDeclaration;
  if (!declaration || !ts.isVariableDeclaration(declaration) || !ts.isIdentifier(declaration.name)) return;
  const values: Expression[] = declaration.initializer ? [declaration.initializer] : [];
  if (declaration.parent.flags & ts.NodeFlags.Const) return values;
  const scope = ts.findAncestor(declaration, (node: Node) => ts.isFunctionLike(node) || ts.isSourceFile(node));
  if (!scope) return values;
  for (const assignment of assignmentsTo(declaration, scope, checker)) values.push(assignment.right);
  return values;
}

// The runtime parts of SQL text that are not provably fixed, or undefined when the text is not
// assembled here.
function unresolvedParts(
  node: Expression,
  call: CallExpression,
  context: PlaceholderContext,
  depth = 0,
): Expression[] | undefined {
  const text = ts.skipOuterExpressions(node);
  if (isAssembled(text))
    return operandsOf(text).flatMap((part) =>
      isFixedPart(part, call, context) ? [] : (unresolvedParts(part, call, context, depth + 1) ?? [part]),
    );
  if (!ts.isIdentifier(text) || depth >= maxVariableDepth) return;
  const values = localValues(text, context.checker);
  // `let scope = 'SELECT ...'; scope += ' OR ...'`: every value the variable can hold is fixed.
  if (values?.length && values.every((value) => isFixedPart(value, call, context))) return [];
  if (!values?.some((value) => isAssembled(ts.skipOuterExpressions(value)))) return;
  if (isFixedPart(text, call, context)) return [];
  return values.flatMap((value) =>
    isFixedPart(value, call, context) ? [] : (unresolvedParts(value, call, context, depth + 1) ?? [value]),
  );
}

function receiverOf(call: CallExpression): Expression | undefined {
  const callee = ts.skipOuterExpressions(call.expression);
  return ts.isPropertyAccessExpression(callee) ? callee.expression : undefined;
}

// `sequelize.query(...)`: the receiver is named `sequelize`, is typed or imported from Sequelize,
// or was created with `new Sequelize(...)`.
function isSequelizeInstance(
  receiver: Expression | undefined,
  library: LibraryCall | undefined,
  context: PlaceholderContext,
): boolean {
  if (hasModule(sequelizeModules, library?.module)) return true;
  if (!receiver) return false;
  const node = ts.skipOuterExpressions(receiver);
  const name = ts.isIdentifier(node) ? node.text : ts.isPropertyAccessExpression(node) ? node.name.text : undefined;
  if (name === 'sequelize') return true;
  return createdBy(
    node,
    (created) => ts.isNewExpression(created) && hasModule(sequelizeModules, context.libraryCall?.(created)?.module),
    context.checker,
  );
}

export {
  hasModule,
  isBuiltInArrayReceiver,
  isPlaceholderList,
  isSequelizeInstance,
  localValues,
  maxVariableDepth,
  receiverOf,
  sequelizeModules,
  unresolvedParts,
};
export type { PlaceholderContext };
