// Syntax and binding semantics that rules share: what a name is bound to rather than its text, the
// static value behind syntax variants, and which code runs when a body runs. Works on both the
// bundled and the native compiler.
import { ts } from '../../performance/engine/compiler.js';
import { importedFrom, moduleName } from '../../security/bindings.js';
import type {
  BinaryExpression,
  CallExpression,
  Expression,
  FunctionLikeDeclaration,
  Identifier,
  Node,
  NewExpression,
  ObjectLiteralElementLike,
  ObjectLiteralExpression,
  ParameterDeclaration,
  PropertyName,
  VariableDeclaration,
} from 'typescript';
import type { CheckerAdapter, ModuleBinding } from '../types.js';

const maxAliasDepth = 8;
const maxMemberDepth = 8;
const maxSpreadDepth = 8;

// Parentheses, `as`, `satisfies`, `!` and `<T>x`. `await` stays: it changes the value.
function unwrapExpression(expression: Expression): Expression;
function unwrapExpression(expression: Expression | undefined): Expression | undefined;
function unwrapExpression(expression: Node): Node;
function unwrapExpression(expression: Node | undefined): Node | undefined;
function unwrapExpression(expression: Node | undefined): Node | undefined {
  return expression && ts.skipOuterExpressions(expression);
}

function outermostExpression(expression: Expression): Expression;
function outermostExpression(expression: Node): Node;
function outermostExpression(expression: Node): Node {
  while (ts.isOuterExpression(expression.parent) && expression.parent.expression === expression) {
    expression = expression.parent;
  }
  return expression;
}

// The property key a numeric literal stands for: `1_000`, `1e3` and `0x3e8` are all '1000'.
function numericKey(text: string): string {
  return String(Number(text.replaceAll('_', '')));
}

function literalKey(node: Node): string | undefined {
  if (ts.isStringLiteralLike(node)) return node.text;
  if (ts.isNumericLiteral(node)) return numericKey(node.text);
  if (ts.isBigIntLiteral(node)) {
    const digits = node.text.replaceAll('_', '').replace(/n$/, '');
    // The AST can carry a partially typed literal in an editor buffer.
    if (/^(?:\d+|0x[\da-f]+|0o[0-7]+|0b[01]+)$/i.test(digits)) return String(BigInt(digits));
  }
  if (ts.isPrefixUnaryExpression(node)) {
    const operand = unwrapExpression(node.operand);
    if (ts.isNumericLiteral(operand)) {
      if (node.operator === ts.SyntaxKind.PlusToken) return numericKey(operand.text);
      if (node.operator === ts.SyntaxKind.MinusToken) return String(-Number(numericKey(operand.text)));
    }
    if (node.operator === ts.SyntaxKind.MinusToken && ts.isBigIntLiteral(operand)) {
      const key = literalKey(operand);
      return key === '0' || key === undefined ? key : '-' + key;
    }
  }
}

// `a`, `'a'`, `1_000`, `['a']` and `[`a`]`; undefined for private names and dynamic computed keys.
function staticPropertyName(name: PropertyName | undefined, checker?: CheckerAdapter): string | undefined {
  if (!name) return;
  if (ts.isIdentifier(name)) return name.text;
  if (ts.isComputedPropertyName(name)) {
    const expr = unwrapExpression(name.expression);
    if (checker && ts.isIdentifier(expr)) {
      const init = constInitializer(expr, checker);
      if (init) return literalKey(init);
    }
    return literalKey(expr);
  }
  return literalKey(name);
}

// `b` for `a.b`, `a['b']`, `a[`b`]`; '0' for `a[0]`. Undefined for `a.#b`, `a[key]` and other nodes.
function staticMemberName(expression: Node): string | undefined {
  if (ts.isPropertyAccessExpression(expression))
    return ts.isIdentifier(expression.name) ? expression.name.text : undefined;
  if (ts.isElementAccessExpression(expression)) return literalKey(unwrapExpression(expression.argumentExpression));
}

// `a.b` and `a['b']`: the receiver a member is read from, and its name.
function memberAccess(node: Node): { receiver: Expression; name: string } | undefined {
  if (!ts.isPropertyAccessExpression(node) && !ts.isElementAccessExpression(node)) return;
  const name = staticMemberName(node);
  return name === undefined ? undefined : { receiver: node.expression, name };
}

// The identifier names a property here, not a variable, so it never refers to a global.
function isPropertyNamePosition(node: Identifier): boolean {
  const parent = node.parent;
  return (
    (ts.isPropertyAccessExpression(parent) && parent.name === node) ||
    (ts.isQualifiedName(parent) && parent.right === node) ||
    (ts.isBindingElement(parent) && parent.propertyName === node)
  );
}

function symbolOf(identifier: Identifier, checker: CheckerAdapter) {
  const parent = identifier.parent;
  return ts.isShorthandPropertyAssignment(parent) && parent.name === identifier
    ? checker.getShorthandAssignmentValueSymbol(parent)
    : checker.getSymbolAtLocation(identifier);
}

// A local `const process`, a parameter `window` or `import Number from ...` shadows the global. Lib
// globals and names the program never declares (`undefined`, `process` without @types/node) do not.
function isUnshadowedGlobal(node: Node, name: string, checker: CheckerAdapter): node is Identifier {
  if (!ts.isIdentifier(node) || node.text !== name || isPropertyNamePosition(node)) return false;
  const declarations = symbolOf(node, checker)?.declarations ?? [];
  return declarations.every((declaration) => declaration.getSourceFile().isDeclarationFile);
}

function constInitializer(identifier: Identifier, checker: CheckerAdapter): Expression | undefined {
  const declaration = symbolOf(identifier, checker)?.declarations?.[0];
  if (
    declaration &&
    ts.isVariableDeclaration(declaration) &&
    declaration.parent.flags & ts.NodeFlags.Const &&
    declaration.initializer
  )
    return unwrapExpression(declaration.initializer);
}

function directGetterValue(property: ObjectLiteralElementLike): Expression | undefined {
  if (!ts.isGetAccessorDeclaration(property) || property.body?.statements.length !== 1) return;
  const [onlyStatement] = property.body.statements;
  if (ts.isReturnStatement(onlyStatement)) return onlyStatement.expression;
}

// Every other identifier under `scope` that resolves to the same symbol as `identifier`.
function referencesOf(identifier: Identifier, scope: Node, checker: CheckerAdapter): Identifier[] {
  const symbol = checker.getSymbolAtLocation(identifier);
  const references: Identifier[] = [];
  (function visit(node: Node): void {
    if (
      ts.isIdentifier(node) &&
      node !== identifier &&
      node.text === identifier.text &&
      (ts.isShorthandPropertyAssignment(node.parent)
        ? checker.getShorthandAssignmentValueSymbol(node.parent)
        : checker.getSymbolAtLocation(node)) === symbol
    )
      references.push(node);
    ts.forEachChild(node, visit);
  })(scope);
  return references;
}

function isImmutableVariable(declaration: VariableDeclaration): boolean {
  if (!ts.isVariableDeclarationList(declaration.parent)) return false;
  const flags = declaration.parent.flags & ts.NodeFlags.BlockScoped;
  return flags === ts.NodeFlags.Const || flags === ts.NodeFlags.Using || flags === ts.NodeFlags.AwaitUsing;
}

function resolveRequiredModule(node: Node, checker: CheckerAdapter): ModuleBinding | undefined {
  if (
    !ts.isCallExpression(node) ||
    !isUnshadowedGlobal(node.expression, 'require', checker) ||
    node.arguments.length !== 1
  )
    return;
  const [specifier] = node.arguments;
  return ts.isStringLiteralLike(specifier) ? { module: moduleName(specifier.text), exported: '*' } : undefined;
}

// `await import('x')` resolves to the module namespace, like `import * as x from 'x'`.
function resolveDynamicImport(node: Node): ModuleBinding | undefined {
  if (!ts.isAwaitExpression(node)) return;
  const load = unwrapExpression(node.expression);
  if (!ts.isCallExpression(load) || load.expression.kind !== ts.SyntaxKind.ImportKeyword) return;
  const [specifier] = load.arguments;
  return load.arguments.length === 1 && ts.isStringLiteralLike(specifier)
    ? { module: moduleName(specifier.text), exported: '*' }
    : undefined;
}

interface ImportBindingOptions {
  includeNamespaceImports?: boolean;
  includeDefaultMembers?: boolean;
  allowRequire?: boolean;
}

// Some driver packages expose their named exports on the default module object too.
function memberBinding(
  owner: ModuleBinding | undefined,
  member: string | undefined,
  options: ImportBindingOptions,
): ModuleBinding | undefined {
  if (!owner || member === undefined) return;
  if (owner.exported === '*' || (owner.exported === 'default' && options.includeDefaultMembers))
    return { module: owner.module, exported: member };
}

function valueBinding(
  expression: Expression | undefined,
  checker: CheckerAdapter,
  seen: Set<Node>,
  options: ImportBindingOptions,
  memberDepth = 0,
): ModuleBinding | undefined {
  const value = unwrapExpression(expression);
  if (!value) return;
  if (ts.isIdentifier(value)) return aliasBinding(value, checker, seen, options);
  if (ts.isPropertyAccessExpression(value) || ts.isElementAccessExpression(value)) {
    if (memberDepth >= maxMemberDepth) return;
    const ownerOptions =
      options.includeNamespaceImports === false ? { ...options, includeNamespaceImports: true } : options;
    const owner = valueBinding(value.expression, checker, seen, ownerOptions, memberDepth + 1);
    return memberBinding(owner, staticMemberName(value), options);
  }
  return (
    resolveDynamicImport(value) ?? (options.allowRequire === false ? undefined : resolveRequiredModule(value, checker))
  );
}

function aliasBinding(
  identifier: Identifier,
  checker: CheckerAdapter,
  seen: Set<Node>,
  options: ImportBindingOptions,
): ModuleBinding | undefined {
  const declaration = symbolOf(identifier, checker)?.declarations?.[0];
  if (!declaration || (options.allowRequire === false && ts.isImportEqualsDeclaration(declaration))) return;
  if (ts.isNamespaceImport(declaration) && options.includeNamespaceImports === false) return;
  if (
    ts.isImportSpecifier(declaration) ||
    ts.isImportClause(declaration) ||
    ts.isNamespaceImport(declaration) ||
    ts.isImportEqualsDeclaration(declaration)
  )
    return importedFrom(identifier, checker);
  if (seen.has(declaration) || seen.size >= maxAliasDepth) return;
  seen.add(declaration);
  if (ts.isVariableDeclaration(declaration))
    return isImmutableVariable(declaration) ? valueBinding(declaration.initializer, checker, seen, options) : undefined;
  if (
    !ts.isBindingElement(declaration) ||
    declaration.dotDotDotToken ||
    declaration.initializer ||
    !ts.isObjectBindingPattern(declaration.parent)
  )
    return;
  const variable = declaration.parent.parent;
  if (!ts.isVariableDeclaration(variable) || !isImmutableVariable(variable)) return;
  const member = declaration.propertyName
    ? staticPropertyName(declaration.propertyName)
    : ts.isIdentifier(declaration.name)
      ? declaration.name.text
      : undefined;
  if (member === undefined) return;
  const ownerOptions =
    options.includeNamespaceImports === false ? { ...options, includeNamespaceImports: true } : options;
  return memberBinding(valueBinding(variable.initializer, checker, seen, ownerOptions), member, options);
}

// The module export an identifier stands for, through imports, requires and immutable aliases:
// `const P = Pool` and `const { Pool } = pg` (with `pg` a namespace or required module) both give
// { module: 'pg', exported: 'Pool' }. Disable require resolution when export names depend on ESM interop.
// Excluding namespace imports affects bare module references while leaving their named members resolvable.
function resolveImportedBinding(
  identifier: Node,
  checker: CheckerAdapter,
  options: ImportBindingOptions = {},
): ModuleBinding | undefined {
  return ts.isIdentifier(identifier) ? aliasBinding(identifier, checker, new Set(), options) : undefined;
}

function isFunctionWithBody(node: Node): node is FunctionLikeDeclaration {
  return (
    ts.isFunctionDeclaration(node) ||
    ts.isFunctionExpression(node) ||
    ts.isArrowFunction(node) ||
    ts.isMethodDeclaration(node) ||
    ts.isGetAccessorDeclaration(node) ||
    ts.isSetAccessorDeclaration(node) ||
    ts.isConstructorDeclaration(node)
  );
}

// A directly invoked expression can be wrapped in parentheses and erased type syntax.
function immediateInvocation(node: Node): CallExpression | NewExpression | undefined {
  if (!ts.isFunctionExpression(node) && !ts.isArrowFunction(node) && !ts.isClassExpression(node)) return;
  let callee: Node = node;
  while (callee.parent && unwrapExpression(callee.parent) === node) callee = callee.parent;
  const parent = callee.parent;
  if (!parent) return;
  if (ts.isCallExpression(parent) && !ts.isClassExpression(node) && parent.expression === callee) return parent;
  if (
    ts.isNewExpression(parent) &&
    parent.expression === callee &&
    (ts.isClassExpression(node) ||
      (ts.isFunctionExpression(node) &&
        !node.asteriskToken &&
        !ts.getModifiers(node)?.some((modifier) => modifier.kind === ts.SyntaxKind.AsyncKeyword)))
  )
    return parent;
}

function functionInvocation(node: FunctionLikeDeclaration): CallExpression | NewExpression | undefined {
  return immediateInvocation(ts.isConstructorDeclaration(node) ? node.parent : node);
}

function hasDefinitelySuppliedArgument(
  parameter: ParameterDeclaration,
  parameters: readonly ParameterDeclaration[],
  invocation: CallExpression | NewExpression,
): boolean {
  let index = 0;
  for (const current of parameters) {
    if (ts.isIdentifier(current.name) && current.name.text === 'this') continue;
    const argument = unwrapExpression(invocation.arguments?.[index++]);
    if (!argument || ts.isSpreadElement(argument)) return false;
    if (current !== parameter) continue;
    return (
      ts.isStringLiteralLike(argument) ||
      ts.isNumericLiteral(argument) ||
      ts.isBigIntLiteral(argument) ||
      ts.isArrayLiteralExpression(argument) ||
      ts.isObjectLiteralExpression(argument) ||
      argument.kind === ts.SyntaxKind.TrueKeyword ||
      argument.kind === ts.SyntaxKind.FalseKeyword ||
      argument.kind === ts.SyntaxKind.NullKeyword
    );
  }
  return false;
}

function isExecutedChild(node: Node, child: Node, body: Node): boolean {
  if (isFunctionWithBody(node)) {
    if (functionInvocation(node)) return child !== node.body || !node.asteriskToken;
    return ts.isComputedPropertyName(child) || ts.isDecorator(child) || ts.isParameter(child);
  }
  if (ts.isParameter(node) && node.parent !== body && isFunctionWithBody(node.parent)) {
    const invocation = functionInvocation(node.parent);
    if (invocation && child === node.initializer)
      return !hasDefinitelySuppliedArgument(node, node.parent.parameters, invocation);
    if (!invocation && !ts.isDecorator(child)) return false;
  }
  if (ts.isPropertyDeclaration(node) && child === node.initializer)
    return Boolean(ts.getCombinedModifierFlags(node) & ts.ModifierFlags.Static || immediateInvocation(node.parent));
  return true;
}

// Whether what follows the invocation waits for it to finish, as in `await (async () => {})()`.
function isAwaited(invocation: Node): boolean {
  let current = invocation;
  while (unwrapExpression(current.parent) === invocation) current = current.parent;
  return ts.isAwaitExpression(current.parent);
}

// What an async function evaluates last before each place it can suspend: the operand of every `await` of its own,
// and the iterable of every `for await`.
function suspensionOperands(asyncBody: Node): Node[] {
  const operands: Node[] = [];
  const pending = [asyncBody];
  for (let node = pending.pop(); node; node = pending.pop()) {
    if (ts.isFunctionLike(node)) continue;
    if (ts.isAwaitExpression(node)) operands.push(node.expression);
    else if (ts.isForOfStatement(node) && node.awaitModifier) operands.push(node.expression);
    ts.forEachChild(node, (child) => {
      pending.push(child);
    });
  }
  return operands;
}

// The suspension operands that bound what runs immediately inside `node`. An invoked async function adds one unless
// the code that follows waits for it; an await inside an already detached function does not make that code wait.
function suspensionsInside(node: Node, outer: readonly Node[]): readonly Node[] {
  if (!isFunctionWithBody(node) || !node.body) return outer;
  if (!ts.getModifiers(node)?.some((modifier) => modifier.kind === ts.SyntaxKind.AsyncKeyword)) return outer;
  const invocation = functionInvocation(node);
  if (!invocation || (outer.length === 0 && isAwaited(invocation))) return outer;
  return [...outer, ...suspensionOperands(node.body)];
}

// An `else` branch never follows what its `then` branch suspended on.
function isInElseOf(node: Node, operand: Node): boolean {
  const contains = (container: Node, inner: Node): boolean => inner.pos >= container.pos && inner.end <= container.end;
  return Boolean(
    ts.findAncestor(
      operand,
      (ancestor) =>
        ts.isIfStatement(ancestor) &&
        Boolean(ancestor.elseStatement && contains(ancestor.elseStatement, node)) &&
        contains(ancestor.thenStatement, operand),
    ),
  );
}

// Whether the node takes effect only after the suspension: it ends no earlier than the operand without being part of
// it, as the assignment in `value = await load()` does.
function runsAfter(node: Node, operand: Node): boolean {
  if (node.end < operand.end || (node.pos >= operand.pos && node.end <= operand.end)) return false;
  return !isInElseOf(node, operand);
}

// Visits `body` and its descendants in source order, skipping what runs only when called: the
// bodies and defaults of uncalled functions, generator bodies, and unconstructed instance field initializers.
// What an invoked async function runs after suspending is skipped too, unless the code that follows awaits it.
// An explicit stack keeps deep operator chains off the call stack.
function forEachExecutedNode(body: Node, visit: (node: Node) => void): void {
  const pending: [Node, readonly Node[]][] = [[body, []]];
  for (let entry = pending.pop(); entry; entry = pending.pop()) {
    const [node, suspensions] = entry;
    if (!suspensions.some((operand) => runsAfter(node, operand))) visit(node);
    const inside = node === body ? suspensions : suspensionsInside(node, suspensions);
    const children: [Node, readonly Node[]][] = [];
    ts.forEachChild(node, (child) => {
      if (node === body || isExecutedChild(node, child, body)) children.push([child, inside]);
    });
    for (let index = children.length - 1; index >= 0; index--) pending.push(children[index]);
  }
}

function isZeroNumber(text: string): boolean {
  return Number(text.replaceAll('_', '')) === 0;
}

// Unshadowed `undefined` and `NaN`, `void x`, zero, `false`, `null` and empty strings.
function staticFalsy(expression: Expression, checker: CheckerAdapter): boolean {
  const value = unwrapExpression(expression);
  if (ts.isIdentifier(value))
    return isUnshadowedGlobal(value, 'undefined', checker) || isUnshadowedGlobal(value, 'NaN', checker);
  if (ts.isVoidExpression(value)) return true;
  if (ts.isPrefixUnaryExpression(value)) {
    const operand = unwrapExpression(value.operand);
    if (value.operator === ts.SyntaxKind.PlusToken || value.operator === ts.SyntaxKind.MinusToken)
      return (
        (ts.isNumericLiteral(operand) && isZeroNumber(operand.text)) ||
        (value.operator === ts.SyntaxKind.MinusToken &&
          ts.isBigIntLiteral(operand) &&
          isZeroNumber(operand.text.replace(/n$/, '')))
      );
  }
  if (ts.isNumericLiteral(value)) return isZeroNumber(value.text);
  if (ts.isBigIntLiteral(value)) return isZeroNumber(value.text.replace(/n$/, ''));
  if (ts.isStringLiteralLike(value)) return value.text === '';
  return value.kind === ts.SyntaxKind.FalseKeyword || value.kind === ts.SyntaxKind.NullKeyword;
}

// `null`, `void x` and an unshadowed `undefined`.
function staticNullish(expression: Expression, checker: CheckerAdapter): boolean {
  const value = unwrapExpression(expression);
  if (ts.isIdentifier(value)) return isUnshadowedGlobal(value, 'undefined', checker);
  return ts.isVoidExpression(value) || value.kind === ts.SyntaxKind.NullKeyword;
}

// Values that are truthy as written: `true`, nonzero numbers, non-empty strings, and what creates an object.
function staticTruthy(expression: Expression, checker: CheckerAdapter): boolean {
  const value = unwrapExpression(expression);
  if (ts.isPrefixUnaryExpression(value)) {
    const isSign = value.operator === ts.SyntaxKind.PlusToken || value.operator === ts.SyntaxKind.MinusToken;
    const operand = unwrapExpression(value.operand);
    const isNumber = ts.isNumericLiteral(operand) || ts.isBigIntLiteral(operand);
    return isSign && isNumber && !staticFalsy(value, checker);
  }
  if (ts.isNumericLiteral(value) || ts.isBigIntLiteral(value) || ts.isStringLiteralLike(value))
    return !staticFalsy(value, checker);
  return (
    value.kind === ts.SyntaxKind.TrueKeyword ||
    ts.isObjectLiteralExpression(value) ||
    ts.isArrayLiteralExpression(value) ||
    ts.isArrowFunction(value) ||
    ts.isFunctionExpression(value) ||
    ts.isNewExpression(value)
  );
}

// Whether the left side alone shows that the right side of `&&`, `||` or `??` never runs.
function neverEvaluatesRight({ left, operatorToken }: BinaryExpression, checker: CheckerAdapter): boolean {
  if (operatorToken.kind === ts.SyntaxKind.AmpersandAmpersandToken) return staticFalsy(left, checker);
  if (operatorToken.kind === ts.SyntaxKind.BarBarToken) return staticTruthy(left, checker);
  if (operatorToken.kind !== ts.SyntaxKind.QuestionQuestionToken) return false;
  return staticTruthy(left, checker) || (staticFalsy(left, checker) && !staticNullish(left, checker));
}

function isPrimitiveGetter(property: ObjectLiteralElementLike): boolean {
  if (!ts.isGetAccessorDeclaration(property) || property.body?.statements.length !== 1) return false;
  const [statement] = property.body.statements;
  if (!ts.isReturnStatement(statement)) return false;
  const value = unwrapExpression(statement.expression);
  return (
    !value ||
    ts.isStringLiteralLike(value) ||
    ts.isNumericLiteral(value) ||
    ts.isBigIntLiteral(value) ||
    value.kind === ts.SyntaxKind.TrueKeyword ||
    value.kind === ts.SyntaxKind.FalseKeyword ||
    value.kind === ts.SyntaxKind.NullKeyword
  );
}

// The own property a read of `key` uses, searching spreads of object literals in place. A setter
// preserves an earlier getter until a data property intervenes. 'unknown' when a dynamic key or
// spread hides the answer; undefined when nothing sets the key.
function effectiveProperty(
  object: ObjectLiteralExpression,
  key: string,
  options?: {
    guardSpreadGetters?: boolean;
    resolveSpread?: (expression: Expression) => ObjectLiteralExpression | undefined;
    checker?: CheckerAdapter;
  },
  spreadDepth = 0,
): ObjectLiteralElementLike | 'unknown' | undefined {
  let setter: ObjectLiteralElementLike | undefined;
  for (const property of object.properties.toReversed()) {
    if (ts.isSpreadAssignment(property)) {
      if (spreadDepth >= maxSpreadDepth) return 'unknown';
      const expression = unwrapExpression(property.expression);
      const spread = ts.isObjectLiteralExpression(expression) ? expression : options?.resolveSpread?.(expression);
      if (!spread) return 'unknown';
      // Spreading reads getters, which can change a different property before its value is copied. Callers that guard
      // spread getters treat any getter this way, including one for the requested key.
      if (
        spread.properties.some(
          (entry) =>
            ts.isGetAccessorDeclaration(entry) &&
            (options?.guardSpreadGetters ||
              (staticPropertyName(entry.name, options?.checker) !== key && !isPrimitiveGetter(entry))),
        )
      )
        return 'unknown';
      const found = effectiveProperty(spread, key, options, spreadDepth + 1);
      if (found === 'unknown') return found;
      if (found !== undefined) return setter ?? found;
      continue;
    }
    const name = staticPropertyName(property.name, options?.checker);
    if (name === undefined && property.name && ts.isComputedPropertyName(property.name)) return 'unknown';
    if (name !== key) continue;
    // A plain colon assignment to __proto__ sets the prototype instead of creating an own property.
    if (name === '__proto__' && ts.isPropertyAssignment(property) && !ts.isComputedPropertyName(property.name))
      continue;
    if (ts.isSetAccessorDeclaration(property)) {
      setter ??= property;
      continue;
    }
    return ts.isGetAccessorDeclaration(property) ? property : (setter ?? property);
  }
  return setter;
}

// An unknown or dynamic accessor name may be the watched key, so it never proves the write unrelated.
function matchesAccessorKey(name: PropertyName, key: string | undefined): boolean {
  const staticName = staticPropertyName(name);
  return key === undefined || staticName === undefined || staticName === key;
}

// An explicit `__proto__: { ... }` sets the literal's prototype, so the prototype's accessors and
// iterator answer later reads. A computed or shorthand `__proto__` stays an own property instead.
function prototypeLiteral(object: ObjectLiteralExpression): ObjectLiteralExpression | undefined {
  const property = object.properties.find(
    (entry) =>
      ts.isPropertyAssignment(entry) &&
      !ts.isComputedPropertyName(entry.name) &&
      staticPropertyName(entry.name) === '__proto__',
  );
  const value = property && ts.isPropertyAssignment(property) ? unwrapExpression(property.initializer) : undefined;
  return value && ts.isObjectLiteralExpression(value) ? value : undefined;
}

function ownGetter(object: ObjectLiteralExpression, key?: string): boolean {
  return object.properties.some(
    (property) => ts.isGetAccessorDeclaration(property) && matchesAccessorKey(property.name, key),
  );
}

function ownSetter(object: ObjectLiteralExpression, key?: string): boolean {
  return object.properties.some(
    (property) => ts.isSetAccessorDeclaration(property) && matchesAccessorKey(property.name, key),
  );
}

// A getter declared in the literal or its prototype runs when its key is read, and its body can rewrite
// the selected property through `this`. A setter runs the same way when its key is written.
function declaresGetter(object: Node, key?: string): boolean {
  if (!ts.isObjectLiteralExpression(object)) return false;
  const prototype = prototypeLiteral(object);
  return (prototype !== undefined && declaresGetter(prototype, key)) || ownGetter(object, key);
}

function declaresSetter(object: Node, key?: string): boolean {
  if (!ts.isObjectLiteralExpression(object)) return false;
  const prototype = prototypeLiteral(object);
  return (prototype !== undefined && declaresSetter(prototype, key)) || ownSetter(object, key);
}

// Whether `Array.from(object)` can call an iterator the object literal or its prototype declares, or
// copies from a spread, whose body can then rewrite the object through `this`. A computed key it
// cannot resolve might be `Symbol.iterator`.
function declaresIterator(object: Node, checker: CheckerAdapter): boolean {
  const literal = ts.isObjectLiteralExpression(object) ? object : undefined;
  const prototype = literal && prototypeLiteral(literal);
  if (!literal) return false;
  if (prototype !== undefined && declaresIterator(prototype, checker)) return true;
  return literal.properties.some((property) => {
    if (ts.isSpreadAssignment(property)) return true;
    if (!ts.isComputedPropertyName(property.name) || staticPropertyName(property.name) !== undefined) {
      return false;
    }
    const key = unwrapExpression(property.name.expression);
    if (!ts.isPropertyAccessExpression(key) && !ts.isElementAccessExpression(key)) return true;
    const member = staticMemberName(key);
    // A known member of the global `Symbol` other than `iterator` cannot be the array iterator.
    return member === undefined || member === 'iterator' || !isUnshadowedGlobal(key.expression, 'Symbol', checker);
  });
}

// Whether `key` ends up set to a value that is not statically falsy: `{ timeout: 0 }`,
// `{ timeout: undefined }` and `{ timeout: 1, ...{ timeout: void 0 } }` are not set. Undefined when
// a spread or computed key hides the answer.
function isEffectivelySet(object: ObjectLiteralExpression, key: string, checker: CheckerAdapter): boolean | undefined {
  const property = effectiveProperty(object, key);
  if (property === 'unknown') return;
  if (property === undefined || ts.isSetAccessorDeclaration(property)) return false;
  if (ts.isPropertyAssignment(property)) return !staticFalsy(property.initializer, checker);
  if (ts.isShorthandPropertyAssignment(property)) return !staticFalsy(property.name, checker);
  if (ts.isGetAccessorDeclaration(property) && property.body) {
    for (const statement of property.body.statements) {
      if (ts.isReturnStatement(statement))
        return Boolean(statement.expression && !staticFalsy(statement.expression, checker));
      let mayReturnEffective = false;
      if (!ts.isFunctionDeclaration(statement)) {
        forEachExecutedNode(statement, (node) => {
          if (
            ts.isReturnStatement(node) &&
            ts.findAncestor(node, ts.isFunctionLike) === property &&
            node.expression &&
            !staticFalsy(node.expression, checker)
          )
            mayReturnEffective = true;
        });
      }
      if (mayReturnEffective) return true;
    }
    return false;
  }
  return true;
}

// The module export a callee names, through aliased, default, namespace and require bindings:
// exported is a named export, 'default', or '*' for a whole required module. A member of a
// namespace, required module or default import (`pg.Pool`, `pg['Pool']`) is that module's export.
function importedMember(target: Expression, checker: CheckerAdapter): ModuleBinding | undefined {
  const callee = unwrapExpression(target);
  if (ts.isIdentifier(callee)) {
    return resolveImportedBinding(callee, checker, { includeNamespaceImports: false, includeDefaultMembers: true });
  }
  if (!ts.isPropertyAccessExpression(callee) && !ts.isElementAccessExpression(callee)) return;
  const member = staticMemberName(callee);
  const owner = resolveImportedBinding(unwrapExpression(callee.expression), checker, { includeDefaultMembers: true });
  if (member === undefined || !owner || (owner.exported !== '*' && owner.exported !== 'default')) return;
  return { module: owner.module, exported: member };
}

export {
  constInitializer,
  declaresGetter,
  declaresIterator,
  declaresSetter,
  directGetterValue,
  effectiveProperty,
  forEachExecutedNode,
  immediateInvocation,
  importedMember,
  isEffectivelySet,
  isPrimitiveGetter,
  isUnshadowedGlobal,
  literalKey,
  memberAccess,
  neverEvaluatesRight,
  outermostExpression,
  referencesOf,
  resolveDynamicImport,
  resolveImportedBinding,
  resolveRequiredModule,
  staticFalsy,
  staticMemberName,
  staticNullish,
  staticPropertyName,
  staticTruthy,
  symbolOf,
  unwrapExpression,
};
