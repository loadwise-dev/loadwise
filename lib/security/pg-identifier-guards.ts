import { ts } from '../shared/analysis/compiler.js';
import { analyzeFragment } from '../performance/datastores/pg-fragments.js';
import { importedFrom } from './bindings.js';
import { isUnshadowedGlobal, symbolOf } from '../shared/analysis/ast-semantics.js';
import type { CallExpression, Expression, Identifier, Node, Statement, VariableDeclaration } from 'typescript';
import type { CheckerAdapter, SymbolAdapter } from '../shared/types.js';
import { normalizeSlashes } from '../shared/system/posix-path.js';
import { unmodifiedListInitializer } from './taint/filename-guard.js';

// A wildcard, negated class, whitespace, broad escape (\S, \x, \u, \p), quote or semicolon could
// let SQL syntax through.
const openAlphabet = /[.'"`;\s]|\[\^|\\[SWDsbxupPtnrvfc0-7]/;
const escapedPunctuation = /\\[\\^$.*+?()[\]{}|/-]/g;
// The characters openAlphabet rejects, which a class range such as `[!-~]` covers without writing.
const openCharacters = [...'.\'"`; \t\n\v\f\r'];
const sqlCharacters = [...openCharacters, ...'-/*$(),='];

function operandsOf(query: Expression): Expression[] {
  const value = ts.skipOuterExpressions(query);
  if (ts.isTemplateExpression(value)) return value.templateSpans.flatMap((span) => operandsOf(span.expression));
  if (ts.isBinaryExpression(value) && value.operatorToken.kind === ts.SyntaxKind.PlusToken)
    return [...operandsOf(value.left), ...operandsOf(value.right)];
  return [value];
}

function hasTopLevelAlternation(source: string) {
  let depth = 0;
  let inClass = false;
  for (let index = 0; index < source.length; index++) {
    const char = source[index];
    if (char === '\\') index++;
    else if (inClass) inClass = char !== ']';
    else if (char === '[') inClass = true;
    else if (char === '(') depth++;
    else if (char === ')') depth--;
    else if (char === '|' && depth === 0) return true;
  }
  return false;
}

function spansOpenCharacter(first: string, last: string, forbidden: string[]) {
  const low = first.codePointAt(0) ?? 0;
  const high = last.codePointAt(0) ?? 0;
  return forbidden.some((char) => {
    const code = char.codePointAt(0) ?? 0;
    return code >= low && code <= high;
  });
}

// The literal character an escape inside a class stands for; `\d` and other letter escapes are sets.
function escapedLiteral(char: string | undefined) {
  return char !== undefined && !/[A-Za-z0-9]/.test(char) ? char : undefined;
}

// A range inside a character class whose span includes a quote, semicolon, dot or whitespace.
function hasOpenRange(source: string, forbidden: string[]) {
  let inClass = false;
  let previous: string | undefined;
  let rangeStart: string | undefined;
  for (let index = 0; index < source.length; index++) {
    const char = source[index];
    if (!inClass) {
      if (char === '\\') index++;
      inClass = char === '[';
      previous = undefined;
      continue;
    }
    if (char === ']') {
      inClass = false;
      continue;
    }
    if (char === '-' && previous !== undefined && rangeStart === undefined && source[index + 1] !== ']') {
      rangeStart = previous;
      continue;
    }
    const literal = char === '\\' ? escapedLiteral(source[++index]) : char;
    if (literal !== undefined && forbidden.includes(literal)) return true;
    if (rangeStart !== undefined && literal !== undefined && spansOpenCharacter(rangeStart, literal, forbidden))
      return true;
    previous = rangeStart === undefined ? literal : undefined;
    rangeStart = undefined;
  }
  return false;
}

// An expression, or the initializer of the `const` it names.
function constantValue(node: Expression, checker: CheckerAdapter): Expression | undefined {
  const value = ts.skipOuterExpressions(node);
  if (!ts.isIdentifier(value)) return value;
  const declaration = checker.getSymbolAtLocation(value)?.valueDeclaration;
  const isConstant =
    declaration && ts.isVariableDeclaration(declaration) && declaration.parent.flags & ts.NodeFlags.Const;
  return isConstant && declaration.initializer ? ts.skipOuterExpressions(declaration.initializer) : undefined;
}

// A fully anchored pattern over a closed alphabet.
function isClosedAnchoredRegex(node: Expression, checker: CheckerAdapter, forbidden = openCharacters) {
  const value = constantValue(node, checker);
  if (!value || !ts.isRegularExpressionLiteral(value)) return false;
  const literal = value.text;
  const flags = literal.slice(literal.lastIndexOf('/') + 1);
  const source = literal.slice(1, literal.lastIndexOf('/'));
  if (flags.includes('m') || !source.startsWith('^') || !source.endsWith('$') || source.endsWith('\\$')) return false;
  // A Unicode intersection is a subset of either operand. Restrict this shortcut to an
  // entire identifier made of two simple, unescaped ranges, never a union or complement.
  if (flags.includes('v')) {
    const intersection = /^\^\[\[([^\\[\]^]-[^\\[\]^])\]&&\[([^\\[\]^]-[^\\[\]^])\]\][+*]?\$$/.exec(source);
    if (intersection) return intersection.slice(1).some((range) => !spansOpenCharacter(range[0], range[2], forbidden));
  }
  return (
    !hasTopLevelAlternation(source) &&
    !hasOpenRange(source, forbidden) &&
    !openAlphabet.test(source.replaceAll(escapedPunctuation, ''))
  );
}

// A literal array or Set, inline or in a const that is never modified.
function literalListValues(node: Expression, checker: CheckerAdapter): readonly string[] | undefined {
  const receiver = ts.skipOuterExpressions(node);
  let value = ts.isIdentifier(receiver) ? unmodifiedListInitializer(receiver, checker) : receiver;
  if (value && ts.isNewExpression(value) && isUnshadowedGlobal(value.expression, 'Set', checker))
    value = value.arguments?.[0] && ts.skipOuterExpressions(value.arguments[0]);
  if (!value || !ts.isArrayLiteralExpression(value) || value.elements.length === 0) return;
  const items: string[] = [];
  for (const element of value.elements) {
    if (!ts.isStringLiteralLike(element)) return;
    items.push(element.text);
  }
  return items;
}

function isLiteralList(node: Expression, checker: CheckerAdapter) {
  return literalListValues(node, checker) !== undefined;
}

// A value the checker resolves to a string without trusting a type assertion on the way: `as string`
// on request data proves nothing, while `text.split(',').join(' ')` or a helper returning
// `String(value)` does.
function isProvenString(node: Expression, checker: CheckerAdapter): boolean {
  let value: Expression = ts.skipParentheses(node);
  for (const seen = new Set<Expression>(); ts.isIdentifier(value) && !seen.has(value);) {
    seen.add(value);
    const declaration = checker.getSymbolAtLocation(value)?.valueDeclaration;
    if (!declaration || !ts.isVariableDeclaration(declaration) || !(declaration.parent.flags & ts.NodeFlags.Const))
      break;
    if (!declaration.initializer) return false;
    value = ts.skipParentheses(declaration.initializer);
  }
  if (ts.isAsExpression(value) || ts.isTypeAssertionExpression(value) || ts.isNonNullExpression(value)) return false;
  const type = checker.getTypeAtLocation(node);
  const members = type.isUnion() ? (type.types ?? []) : [type];
  return members.length > 0 && members.every((member) => member.flags & ts.TypeFlags.StringLike);
}

function isLookupFallback(node: Expression) {
  const value = ts.skipOuterExpressions(node);
  if (!ts.isBinaryExpression(value) || !ts.isStringLiteralLike(ts.skipOuterExpressions(value.right))) return false;
  const operator = value.operatorToken.kind;
  return operator === ts.SyntaxKind.QuestionQuestionToken || operator === ts.SyntaxKind.BarBarToken;
}

const readOnlyTableCache = new WeakMap<VariableDeclaration, boolean>();

// Every reference reads a member of the table; an assignment, `delete` or escape could add a key.
function isReadOnlyTable(table: Identifier, declaration: VariableDeclaration, checker: CheckerAdapter) {
  const cached = readOnlyTableCache.get(declaration);
  if (cached !== undefined) return cached;
  const readOnly = !isExported(declaration) && !tableEscapes(table, declaration, checker);
  readOnlyTableCache.set(declaration, readOnly);
  return readOnly;
}

function isExported(declaration: VariableDeclaration) {
  const statement = declaration.parent.parent;
  return (
    ts.isVariableStatement(statement) &&
    !!statement.modifiers?.some((modifier) => modifier.kind === ts.SyntaxKind.ExportKeyword)
  );
}

function tableEscapes(table: Identifier, declaration: VariableDeclaration, checker: CheckerAdapter) {
  const symbol = checker.getSymbolAtLocation(table);
  return !!(function escapes(node: Node): boolean | undefined {
    // `export { T }` and `{ T }` resolve to an alias or property symbol, so they are matched by name.
    if (
      ts.isIdentifier(node) &&
      node.text === table.text &&
      (ts.isExportSpecifier(node.parent) || ts.isShorthandPropertyAssignment(node.parent))
    )
      return true;
    if (ts.isIdentifier(node) && node !== declaration.name && checker.getSymbolAtLocation(node) === symbol) {
      const access = node.parent;
      if (
        !(ts.isElementAccessExpression(access) || ts.isPropertyAccessExpression(access)) ||
        access.expression !== node
      )
        return true;
      // Covers `T[k] = v`, `(T[k]) = v`, `T[k]! = v`, `[T[k]] = [v]`, `for (T[k] of xs)` and `T[k]++`.
      if (ts.isAssignmentTarget(access)) return true;
      let use = access.parent;
      while (ts.isParenthesizedExpression(use) || ts.isNonNullExpression(use)) use = use.parent;
      if (ts.isDeleteExpression(use)) return true;
    }
    return ts.forEachChild(node, escapes);
  })(declaration.getSourceFile());
}

// `SORT_COLUMNS[sort] ?? 'created_at'`, directly or through a const: a lookup in a file-local const
// object whose values are all string literals and that is never written. Any key yields one of
// those strings, `undefined`, or an inherited built-in such as `constructor` whose text no request
// chooses.
function isFixedMapLookup(node: Expression, checker: CheckerAdapter): boolean {
  let value = constantValue(node, checker);
  if (value && isLookupFallback(value) && ts.isBinaryExpression(value)) value = ts.skipOuterExpressions(value.left);
  if (!value || !ts.isElementAccessExpression(value)) return false;
  const table = ts.skipOuterExpressions(value.expression);
  if (!ts.isIdentifier(table)) return false;
  const declaration = checker.getSymbolAtLocation(table)?.valueDeclaration;
  if (!declaration || !ts.isVariableDeclaration(declaration) || !(declaration.parent.flags & ts.NodeFlags.Const))
    return false;
  const object = declaration.initializer && ts.skipOuterExpressions(declaration.initializer);
  return (
    !!object &&
    ts.isObjectLiteralExpression(object) &&
    object.properties.length > 0 &&
    object.properties.every(
      (property) =>
        ts.isPropertyAssignment(property) && ts.isStringLiteralLike(ts.skipOuterExpressions(property.initializer)),
    ) &&
    isReadOnlyTable(table, declaration, checker)
  );
}

// A parameter declared as a string literal or a union of them: `table: 'orders' | 'users'`. Only a
// declared parameter type counts: an inferred literal type, such as an `as const` field, says
// nothing once the object escapes. A decorated parameter, such as NestJS `@Query('sort')`, is filled
// from the request without checking its type, and a reassigned one may no longer hold the union.
function isStringLiteralUnionParameter(node: Expression, checker: CheckerAdapter) {
  const value = ts.skipOuterExpressions(node);
  const declaration = ts.isIdentifier(value) ? checker.getSymbolAtLocation(value)?.valueDeclaration : undefined;
  if (!declaration || !ts.isParameter(declaration) || !declaration.type) return false;
  if (ts.getDecorators(declaration)?.length) return false;
  if (ts.isIdentifier(value) && isReassigned(declaration.parent, declaration, value.text, checker)) return false;
  const type = checker.getTypeAtLocation(value);
  const members = type.isUnion() ? (type.types ?? []) : [type];
  return members.length > 0 && members.every((member) => member.flags & ts.TypeFlags.StringLiteral);
}

// `String(value)` of a value already proven to be a string is that value.
function stringConversionOperand(node: Expression, checker: CheckerAdapter): Expression | undefined {
  const call = ts.skipOuterExpressions(node);
  if (!ts.isCallExpression(call) || call.arguments.length !== 1) return;
  const [operand] = call.arguments;
  const callee = ts.skipOuterExpressions(call.expression);
  return isUnshadowedGlobal(callee, 'String', checker) && isProvenString(operand, checker) ? operand : undefined;
}

function staticAccessPath(node: Expression): { root: Identifier; path: readonly string[] } | undefined {
  const path: string[] = [];
  let current = ts.skipOuterExpressions(node);
  while (ts.isPropertyAccessExpression(current) || ts.isElementAccessExpression(current)) {
    if (ts.isPropertyAccessExpression(current)) {
      path.unshift(current.name.text);
    } else {
      const key = ts.skipOuterExpressions(current.argumentExpression);
      if (!ts.isStringLiteralLike(key)) return;
      path.unshift(key.text);
    }
    current = ts.skipOuterExpressions(current.expression);
  }
  return ts.isIdentifier(current) ? { root: current, path } : undefined;
}

function isNamed(node: Expression, name: string | Identifier, checker: CheckerAdapter) {
  const value = ts.skipOuterExpressions(stringConversionOperand(node, checker) ?? node);
  const access = staticAccessPath(value);
  if (!access) return false;
  if (typeof name !== 'string') {
    const symbol = checker.getSymbolAtLocation(name);
    return !access.path.length && !!symbol && checker.getSymbolAtLocation(access.root) === symbol;
  }
  const text = access.path.length ? `${access.root.text}.${access.path.join('.')}` : access.root.text;
  return text === name;
}

// `/^[a-z_]+$/.test(name)`, `ALLOWED.includes(name)` or `ALLOWED.has(name)` with a literal list.
function isValidation(condition: Expression, name: string | Identifier, checker: CheckerAdapter) {
  const call = ts.skipOuterExpressions(condition);
  if (!ts.isCallExpression(call) || !ts.isPropertyAccessExpression(call.expression)) return false;
  if (call.arguments.length !== 1 || !isNamed(call.arguments[0], name, checker)) return false;
  const method = call.expression.name.text;
  const receiver = call.expression.expression;
  if (method === 'test') return isClosedAnchoredRegex(receiver, checker, sqlCharacters);
  return (method === 'includes' || method === 'has') && isLiteralList(receiver, checker);
}

// `!valid(name)` among the `||` operands: when the whole condition is false every operand is false.
function rejectsInvalid(condition: Expression, name: Identifier, checker: CheckerAdapter): boolean {
  const value = ts.skipOuterExpressions(condition);
  if (ts.isBinaryExpression(value) && value.operatorToken.kind === ts.SyntaxKind.BarBarToken)
    return rejectsInvalid(value.left, name, checker) || rejectsInvalid(value.right, name, checker);
  return (
    ts.isPrefixUnaryExpression(value) &&
    value.operator === ts.SyntaxKind.ExclamationToken &&
    isValidation(value.operand, name, checker)
  );
}

// `&&` operands: when the whole condition is true every operand is true.
function confirmsValid(condition: Expression, name: Identifier, checker: CheckerAdapter): boolean {
  const value = ts.skipOuterExpressions(condition);
  if (ts.isBinaryExpression(value) && value.operatorToken.kind === ts.SyntaxKind.AmpersandAmpersandToken)
    return confirmsValid(value.left, name, checker) || confirmsValid(value.right, name, checker);
  return isValidation(value, name, checker);
}

function exits(statement: Statement): boolean {
  if (ts.isReturnStatement(statement) || ts.isThrowStatement(statement)) return true;
  return (
    ts.isBlock(statement) &&
    statement.statements.length > 0 &&
    exits(statement.statements[statement.statements.length - 1])
  );
}

function isReassigned(scope: Node, declaration: Node, name: string, checker: CheckerAdapter) {
  return !!(function visit(node: Node): boolean | undefined {
    if (
      ts.isIdentifier(node) &&
      node.text === name &&
      ts.isAssignmentTarget(node) &&
      symbolOf(node, checker)?.valueDeclaration === declaration
    )
      return true;
    return ts.forEachChild(node, visit);
  })(scope);
}

function precedingGuard(statements: readonly Node[], child: Node, name: Identifier, checker: CheckerAdapter) {
  return statements
    .slice(0, statements.indexOf(child))
    .some(
      (statement) =>
        ts.isIfStatement(statement) &&
        !statement.elseStatement &&
        exits(statement.thenStatement) &&
        rejectsInvalid(statement.expression, name, checker),
    );
}

// The query runs only after `name` passed a regex or allowlist check, and the name is not
// rewritten.
function isValidatedIdentifier(identifier: Identifier, call: CallExpression, checker: CheckerAdapter) {
  const declaration = checker.getSymbolAtLocation(identifier)?.valueDeclaration;
  if (!declaration) return false;
  const isParameter = ts.isParameter(declaration) && ts.isIdentifier(declaration.name);
  const isConstant = ts.isVariableDeclaration(declaration) && !!(declaration.parent.flags & ts.NodeFlags.Const);
  if (!isParameter && !isConstant) return false;
  const name = identifier.text;
  const fn = ts.findAncestor(call, ts.isFunctionLike);
  const body = fn && 'body' in fn ? fn.body : undefined;
  if (!fn || !body) return false;

  // The guard is looked for first: the rewrite check walks the whole function, and most values have
  // no guard.
  for (
    let child: Node = call, parent: Node | undefined = call.parent;
    parent && child !== fn;
    child = parent, parent = parent.parent
  ) {
    if (
      (ts.isIfStatement(parent) &&
        parent.thenStatement === child &&
        confirmsValid(parent.expression, identifier, checker)) ||
      (ts.isBlock(parent) && precedingGuard(parent.statements, child, identifier, checker))
    )
      return !isReassigned(body, declaration, name, checker);
  }
  return false;
}

function resolveAliasedSymbol(symbol: SymbolAdapter | undefined, checker: CheckerAdapter): SymbolAdapter | undefined {
  return symbol && symbol.flags & ts.SymbolFlags.Alias ? checker.getAliasedSymbol(symbol) : symbol;
}

function isPgSourceDeclaration(node: Node): boolean {
  const file = normalizeSlashes(node.getSourceFile().fileName);
  return /(?:^|\/)node_modules\/(?:@types\/)?pg(?:\/|$)/.test(file);
}

function isPgReceiver(expression: Expression, checker: CheckerAdapter): boolean {
  const receiver = ts.skipOuterExpressions(expression);
  if (!ts.isIdentifier(receiver)) return false;
  const binding = importedFrom(receiver, checker);
  if (binding?.module === 'pg') return !binding.exported || binding.exported === 'default' || binding.exported === '*';
  // A local re-export (`export { default } from 'pg'`) still resolves to the pg package declarations.
  const symbol = checker.getSymbolAtLocation(receiver);
  if (!symbol || !(symbol.flags & ts.SymbolFlags.Alias)) return false;
  return Boolean(resolveAliasedSymbol(symbol, checker)?.declarations?.some(isPgSourceDeclaration));
}

function isPgEscapeIdentifierCall(node: Expression, checker: CheckerAdapter, depth = 2): boolean {
  const value = ts.skipOuterExpressions(node);
  if (ts.isIdentifier(value)) {
    if (depth <= 0) return false;
    const declaration = resolveAliasedSymbol(checker.getSymbolAtLocation(value), checker)?.valueDeclaration;
    return Boolean(
      declaration &&
      ts.isVariableDeclaration(declaration) &&
      Boolean(declaration.parent.flags & ts.NodeFlags.Const) &&
      declaration.initializer &&
      isPgEscapeIdentifierCall(declaration.initializer, checker, depth - 1),
    );
  }
  if (!ts.isCallExpression(value) || value.arguments.length !== 1) return false;
  const callee = ts.skipOuterExpressions(value.expression);
  if (ts.isPropertyAccessExpression(callee)) {
    if (callee.name.text !== 'escapeIdentifier') return false;
    return isPgReceiver(callee.expression, checker);
  }
  if (!ts.isIdentifier(callee)) return false;
  const target = resolveAliasedSymbol(checker.getSymbolAtLocation(callee), checker);
  if (target?.name === 'escapeIdentifier' && target.declarations?.some(isPgSourceDeclaration)) return true;
  if (
    target?.valueDeclaration &&
    ts.isVariableDeclaration(target.valueDeclaration) &&
    Boolean(target.valueDeclaration.parent.flags & ts.NodeFlags.Const) &&
    target.valueDeclaration.initializer
  ) {
    const init = ts.skipOuterExpressions(target.valueDeclaration.initializer);
    if (
      ts.isPropertyAccessExpression(init) &&
      init.name.text === 'escapeIdentifier' &&
      isPgReceiver(init.expression, checker) &&
      resolveAliasedSymbol(checker.getSymbolAtLocation(init.name), checker)?.declarations?.some(isPgSourceDeclaration)
    ) {
      return true;
    }
  }
  const binding = importedFrom(callee, checker);
  return binding?.module === 'pg' && binding.exported === 'escapeIdentifier';
}

// True when the literal SQL text before `target` leaves a single-quoted string open, where identifier
// escaping does not protect the value.
function isInsideSingleQuotes(query: Expression, target: Expression, checker: CheckerAdapter) {
  let open = false;
  let found = false;
  const countQuotes = (text: string) => {
    if (found) return;
    for (const char of text) if (char === "'") open = !open;
  };
  const visit = (node: Expression) => {
    if (found) return;
    const value = ts.skipOuterExpressions(node);
    if (value === target) found = true;
    else if (ts.isTemplateExpression(value)) {
      countQuotes(value.head.text);
      for (const span of value.templateSpans) {
        visit(span.expression);
        countQuotes(span.literal.text);
      }
    } else if (ts.isBinaryExpression(value) && value.operatorToken.kind === ts.SyntaxKind.PlusToken) {
      visit(value.left);
      visit(value.right);
    } else {
      // A fixed const prefix resolves to text whose quotes still count.
      const text = analyzeFragment(value, checker);
      if (typeof text === 'string') countQuotes(text);
    }
  };
  visit(query);
  return open;
}

// True when every runtime part of the SQL text is an identifier validated before the query runs,
// escaped with node-postgres's `escapeIdentifier`, or satisfies an optional caller-provided exemption
// (such as a bound placeholder list).
function allRuntimePartsValidated(
  query: Expression,
  call: CallExpression,
  checker: CheckerAdapter,
  isExtraSafe?: (operand: Expression) => boolean,
) {
  const unknown = operandsOf(query).filter((operand) => analyzeFragment(operand, checker) === undefined);
  return (
    unknown.length > 0 &&
    unknown.every(
      (operand) =>
        isExtraSafe?.(operand) ||
        (isPgEscapeIdentifierCall(operand, checker) && !isInsideSingleQuotes(query, operand, checker)) ||
        isFixedMapLookup(operand, checker) ||
        isStringLiteralUnionParameter(operand, checker) ||
        (ts.isIdentifier(operand) && isValidatedIdentifier(operand, call, checker)),
    )
  );
}

export {
  allRuntimePartsValidated,
  isFixedMapLookup,
  isValidatedIdentifier,
  isValidation,
  isClosedAnchoredRegex,
  isLiteralList,
  literalListValues,
  operandsOf,
  staticAccessPath,
  stringConversionOperand,
};
