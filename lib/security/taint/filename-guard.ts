import { isDefaultLibrary, ts } from '../../performance/engine/compiler.js';
import type {
  ElementAccessExpression,
  Expression,
  Identifier,
  Node,
  PropertyAccessExpression,
  SourceFile,
  VariableDeclaration,
} from 'typescript';
import type { CheckerAdapter } from '../../shared/types.js';
import { isUnshadowedGlobal } from '../../shared/analysis/ast-semantics.js';
import { isRequireCall } from '../bindings.js';
import type { SubjectTest } from '../types/condition-guards.js';

// Each accepted range stays within ASCII digits or one case of letters. A hyphen at the edge is
// literal.
const safeClass = /\[-?(?:[a-z]-[a-z]|[A-Z]-[A-Z]|\d-\d|\\[dw.-]|[A-Za-z0-9_.])+-?\]/g;
const extension =
  /\\\.(?:[A-Za-z0-9]+|\([A-Za-z0-9]+(?:\|[A-Za-z0-9]+)+\)|\[(?:[a-z]-[a-z]|[A-Z]-[A-Z]|\d-\d|[A-Za-z0-9])+\]\+)$/;

function isFilenamePattern(expression: Expression) {
  if (!ts.isRegularExpressionLiteral(expression)) return false;
  const anchored = /^\/\^(.+)\$\/i?$/.exec(expression.text);
  if (!anchored) return false;
  // A stem can contain only filename characters, captures and quantifiers. If the format has an
  // extension, it must require at least one ASCII alphanumeric character after the final dot.
  // Without a required extension, an allowed dot could form an entire special directory component.
  if (anchored[1].includes('.') && !extension.test(anchored[1])) return false;
  const stem = anchored[1]
    .replace(extension, '')
    .replaceAll(safeClass, 'x')
    .replaceAll(/\\[dw.]|\{\d+(?:,\d*)?\}/g, 'x');
  return /^[A-Za-z0-9_()+*?-]+$/.test(stem);
}

function constantOf(node: Node, checker: CheckerAdapter): VariableDeclaration | undefined {
  const declaration = checker.getSymbolAtLocation(node)?.valueDeclaration;
  return declaration && ts.isVariableDeclaration(declaration) && declaration.parent.flags & ts.NodeFlags.Const
    ? declaration
    : undefined;
}

function onlyRegexCalls(declaration: VariableDeclaration) {
  const statement = declaration.parent.parent;
  if (
    ts.isVariableStatement(statement) &&
    statement.modifiers?.some((modifier) => modifier.kind === ts.SyntaxKind.ExportKeyword)
  )
    return false;
  const declaredName = ts.isIdentifier(declaration.name) ? declaration.name.text : undefined;
  // A const regex is still an object. Decline aliases, exported names and mutations of its methods.
  function escapes(node: Node): boolean | undefined {
    if (node !== declaration.name && ts.isIdentifier(node) && node.text === declaredName) {
      const access = node.parent;
      return !(
        ts.isPropertyAccessExpression(access) &&
        access.expression === node &&
        ['exec', 'test'].includes(access.name.text) &&
        ts.isCallExpression(access.parent) &&
        access.parent.expression === access
      );
    }
    return ts.forEachChild(node, escapes);
  }
  return !escapes(declaration.getSourceFile());
}

interface ReadPolicy {
  isRead: (reference: Identifier, checker: CheckerAdapter) => boolean;
  // An exported list is read by its importers. A Map stays file-local.
  exportable: boolean;
}

const readOnlyCollections = new WeakMap<ReadPolicy, WeakMap<CheckerAdapter, WeakMap<VariableDeclaration, boolean>>>();
const commonJsFiles = new WeakMap<SourceFile, boolean>();
// Members of an array or Set that read it. Any other member, such as `push`, `valueOf` or
// `__proto__`, may change or replace it.
const listReadMembers = new Set([
  'includes',
  'has',
  'indexOf',
  'lastIndexOf',
  'join',
  'map',
  'filter',
  'some',
  'every',
  'find',
  'findIndex',
  'findLast',
  'findLastIndex',
  'forEach',
  'slice',
  'concat',
  'flat',
  'flatMap',
  'reduce',
  'reduceRight',
  'entries',
  'keys',
  'values',
  'at',
  'toString',
  'toLocaleString',
  'toSorted',
  'toReversed',
  'toSpliced',
  'with',
  'length',
  'size',
]);
// `list.push.call(...)` runs a member with another receiver or arguments.
const rebindingMembers = new Set(['call', 'apply', 'bind']);
const portableFilenameKey = /^[A-Za-z0-9_-]+(?:\.[A-Za-z0-9_-]+)*$/;
const reservedWindowsName = /^(?:CON|PRN|AUX|NUL|COM[0-9]|LPT[0-9])(?:\.|$)/i;

// `module.exports` or `exports.name`.
function isExportsReference(node: Node): boolean {
  return (
    ts.isPropertyAccessExpression(node) &&
    ts.isIdentifier(node.expression) &&
    (node.expression.text === 'exports' || (node.expression.text === 'module' && node.name.text === 'exports'))
  );
}

function usesCommonJs(node: Node): boolean {
  return isExportsReference(node) || isRequireCall(node) || !!ts.forEachChild(node, usesCommonJs);
}

// An ES module or a Node CommonJS file keeps its top-level names to itself. A classic browser
// script shares them with every other script on the page.
function hasOwnTopLevelScope(sourceFile: SourceFile): boolean {
  if (ts.isExternalModule(sourceFile) || /\.[cm][jt]s$/i.test(sourceFile.fileName)) return true;
  let commonJs = commonJsFiles.get(sourceFile);
  if (commonJs === undefined) commonJsFiles.set(sourceFile, (commonJs = usesCommonJs(sourceFile)));
  return commonJs;
}

// A const whose every reference in its file or block passes `policy.isRead`. An alias or argument
// could add an entry, and so could an export unless the policy allows it.
function onlyReads(declaration: VariableDeclaration, checker: CheckerAdapter, policy: ReadPolicy): boolean {
  const statement = declaration.parent.parent;
  if (!ts.isVariableStatement(statement) || !ts.isIdentifier(declaration.name)) return false;
  const exported = statement.modifiers?.some((modifier) => modifier.kind === ts.SyntaxKind.ExportKeyword);
  if (exported && !policy.exportable) return false;
  const scope = statement.parent;
  if (!ts.isBlock(scope) && !(ts.isSourceFile(scope) && hasOwnTopLevelScope(scope))) return false;
  const { name } = declaration;
  const binding = checker.getSymbolAtLocation(name);
  if (!binding) return false;
  let byChecker = readOnlyCollections.get(policy);
  if (!byChecker) readOnlyCollections.set(policy, (byChecker = new WeakMap()));
  let cache = byChecker.get(checker);
  if (!cache) byChecker.set(checker, (cache = new WeakMap()));
  const known = cache.get(declaration);
  if (known !== undefined) return known;

  function escapes(node: Node): boolean | undefined {
    if (node !== name && ts.isIdentifier(node) && node.text === name.text) {
      const parent = node.parent;
      if (ts.isExportSpecifier(parent)) return policy.exportable ? undefined : true;
      const symbol = ts.isShorthandPropertyAssignment(parent)
        ? checker.getShorthandAssignmentValueSymbol(parent)
        : checker.getSymbolAtLocation(node);
      if (symbol === binding) return !policy.isRead(node, checker);
    }
    return ts.forEachChild(node, escapes);
  }

  const readOnly = !escapes(scope);
  cache.set(declaration, readOnly);
  return readOnly;
}

function isMapRead(reference: Identifier): boolean {
  const parent = reference.parent;
  return (
    ts.isPropertyAccessExpression(parent) &&
    parent.expression === reference &&
    (parent.name.text === 'has' || parent.name.text === 'get') &&
    ts.isCallExpression(parent.parent) &&
    parent.parent.expression === parent
  );
}

// `list.length`, `list[0]` or `list.map(...)`: a listed read member or an element read by a
// numeric literal, not written, deleted or rebound with `call`, `apply` or `bind`.
function isMemberRead(access: PropertyAccessExpression | ElementAccessExpression): boolean {
  if (ts.isAssignmentTarget(access)) return false;
  let use = access.parent;
  while (ts.isParenthesizedExpression(use) || ts.isNonNullExpression(use)) use = use.parent;
  if (ts.isDeleteExpression(use)) return false;
  if (ts.isPropertyAccessExpression(use) && use.expression === access && rebindingMembers.has(use.name.text))
    return false;
  if (ts.isPropertyAccessExpression(access)) return listReadMembers.has(access.name.text);
  const key = access.argumentExpression;
  // A computed key such as `list[method]` can name any member.
  return ts.isNumericLiteral(key) || (ts.isStringLiteralLike(key) && listReadMembers.has(key.text));
}

// `String(list)`, `JSON.stringify(list)` or `Array.from(list)` with the built-in globals.
function isConversionArgument(reference: Identifier, checker: CheckerAdapter): boolean {
  const call = reference.parent;
  if (!ts.isCallExpression(call) || call.arguments[0] !== reference) return false;
  const callee = ts.skipOuterExpressions(call.expression);
  if (isUnshadowedGlobal(callee, 'String', checker)) return true;
  if (!ts.isPropertyAccessExpression(callee)) return false;
  const owner = ts.skipOuterExpressions(callee.expression);
  const method = callee.name.text;
  return (
    (method === 'stringify' && isUnshadowedGlobal(owner, 'JSON', checker)) ||
    (method === 'from' && isUnshadowedGlobal(owner, 'Array', checker))
  );
}

// `module.exports = list`, `exports.name = list` or `module.exports = { list }`.
function isCommonJsExportValue(reference: Identifier): boolean {
  const parent = reference.parent;
  const property =
    ts.isShorthandPropertyAssignment(parent) || (ts.isPropertyAssignment(parent) && parent.initializer === reference);
  const value = property && ts.isObjectLiteralExpression(parent.parent) ? parent.parent : reference;
  const assignment = value.parent;
  if (!ts.isBinaryExpression(assignment) || assignment.operatorToken.kind !== ts.SyntaxKind.EqualsToken) return false;
  if (assignment.right !== value) return false;
  for (let target = assignment.left; ts.isPropertyAccessExpression(target); target = target.expression)
    if (isExportsReference(target)) return true;
  return false;
}

// A use that reads the list's entries or exports it, without handing it to other code in this file.
function isListRead(reference: Identifier, checker: CheckerAdapter): boolean {
  const parent = reference.parent;
  if (
    (ts.isPropertyAccessExpression(parent) || ts.isElementAccessExpression(parent)) &&
    parent.expression === reference
  )
    return isMemberRead(parent);
  if (ts.isForOfStatement(parent)) return parent.expression === reference;
  return (
    isConversionArgument(reference, checker) ||
    isCommonJsExportValue(reference) ||
    ts.isSpreadElement(parent) ||
    ts.isSpreadAssignment(parent) ||
    ts.isTemplateSpan(parent) ||
    (ts.isBinaryExpression(parent) && parent.operatorToken.kind === ts.SyntaxKind.PlusToken)
  );
}

const mapPolicy: ReadPolicy = { isRead: isMapRead, exportable: false };
const listPolicy: ReadPolicy = { isRead: isListRead, exportable: true };

// The array or `new Set(...)` that `list` names, declared `const` in this file or imported, when no
// use in its declaring file can add an entry. A mutation in an importing file is not checked.
function unmodifiedListInitializer(list: Identifier, checker: CheckerAdapter): Expression | undefined {
  let symbol = checker.getSymbolAtLocation(list);
  if (symbol && symbol.flags & ts.SymbolFlags.Alias) symbol = checker.getAliasedSymbol(symbol);
  const declaration = symbol?.valueDeclaration;
  if (!declaration || !ts.isVariableDeclaration(declaration) || !(declaration.parent.flags & ts.NodeFlags.Const))
    return;
  const initializer = declaration.initializer && ts.skipOuterExpressions(declaration.initializer);
  if (!initializer || !(ts.isArrayLiteralExpression(initializer) || ts.isNewExpression(initializer))) return;
  return onlyReads(declaration, checker, listPolicy) ? initializer : undefined;
}

function finiteFilenameMap(receiver: Expression, checker: CheckerAdapter): boolean {
  const declaration = ts.isIdentifier(receiver) ? constantOf(receiver, checker) : undefined;
  const map = ts.skipOuterExpressions(declaration?.initializer ?? receiver);
  if (!ts.isNewExpression(map) || map.arguments?.length !== 1) return false;
  const constructor = ts.skipOuterExpressions(map.expression);
  if (!ts.isIdentifier(constructor) || constructor.text !== 'Map') return false;
  const declarations = checker.getSymbolAtLocation(constructor)?.declarations;
  if (!declarations?.some((candidate) => isDefaultLibrary(checker, candidate.getSourceFile()))) return false;
  const entries = ts.skipOuterExpressions(map.arguments[0]);
  if (!ts.isArrayLiteralExpression(entries) || entries.elements.length === 0) return false;
  return (
    entries.elements.every((entry) => {
      if (!ts.isArrayLiteralExpression(entry) || entry.elements.length !== 2) return false;
      const [key, value] = entry.elements;
      return (
        ts.isStringLiteralLike(key) &&
        portableFilenameKey.test(key.text) &&
        !reservedWindowsName.test(key.text) &&
        !ts.isSpreadElement(value) &&
        !ts.isOmittedExpression(value)
      );
    }) &&
    (!declaration || onlyReads(declaration, checker, mapPolicy))
  );
}

// Return undefined when a condition belongs to another guard family, such as an array allowlist.
function filenameValidation(condition: Expression, isSubject: SubjectTest, checker: CheckerAdapter) {
  const match = ts.isIdentifier(condition) ? constantOf(condition, checker) : undefined;
  const call = match?.initializer ? ts.skipOuterExpressions(match.initializer) : condition;
  if (!ts.isCallExpression(call) || !ts.isPropertyAccessExpression(call.expression)) return;
  const { expression, name } = call.expression;
  if (
    name.text === 'has' &&
    call.arguments.length === 1 &&
    isSubject(call.arguments[0]) &&
    finiteFilenameMap(ts.skipOuterExpressions(expression), checker)
  )
    return true;
  if (name.text !== 'test' && name.text !== 'exec') return;
  if (call.arguments.length !== 1 || !isSubject(call.arguments[0])) return false;
  const receiver = ts.skipOuterExpressions(expression);
  if (!ts.isIdentifier(receiver)) return isFilenamePattern(receiver);
  const pattern = constantOf(receiver, checker);
  return (
    !!pattern?.initializer && isFilenamePattern(ts.skipOuterExpressions(pattern.initializer)) && onlyRegexCalls(pattern)
  );
}

// A portable component cannot introduce a directory, drive prefix, or dot-only parent.
const excludedFilenameParts = ['/', '\\', ':', '.', '..'];

function excludesFilenamePart(condition: Expression, truth: boolean, part: string, isSubject: SubjectTest) {
  function searches(expression: Expression, methodName: string) {
    const call = ts.skipOuterExpressions(expression);
    if (!ts.isCallExpression(call) || !ts.isPropertyAccessExpression(call.expression)) return false;
    const method = call.expression;
    const [argument] = call.arguments;
    return (
      method.name.text === methodName &&
      isSubject(method.expression) &&
      call.arguments.length === 1 &&
      ts.isStringLiteralLike(argument) &&
      (argument.text === part || (part === '..' && argument.text === '.'))
    );
  }
  if (!truth && searches(condition, 'includes')) return true;
  if (ts.isBinaryExpression(condition) && searches(condition.left, 'indexOf')) {
    const index = ts.skipOuterExpressions(condition.right);
    const zero = ts.isNumericLiteral(index) && Number(index.text) === 0;
    const operand =
      ts.isPrefixUnaryExpression(index) && index.operator === ts.SyntaxKind.MinusToken
        ? ts.skipOuterExpressions(index.operand)
        : undefined;
    const minusOne = operand && ts.isNumericLiteral(operand) && Number(operand.text) === 1;
    const operator = condition.operatorToken.kind;
    if (zero)
      return truth ? operator === ts.SyntaxKind.LessThanToken : operator === ts.SyntaxKind.GreaterThanEqualsToken;
    if (minusOne)
      return truth
        ? operator === ts.SyntaxKind.EqualsEqualsEqualsToken || operator === ts.SyntaxKind.EqualsEqualsToken
        : operator === ts.SyntaxKind.ExclamationEqualsEqualsToken ||
            operator === ts.SyntaxKind.ExclamationEqualsToken ||
            operator === ts.SyntaxKind.GreaterThanToken;
  }
  if (part !== '.' && part !== '..') return false;
  if (!ts.isBinaryExpression(condition)) return false;
  const expected = truth ? ts.SyntaxKind.ExclamationEqualsEqualsToken : ts.SyntaxKind.EqualsEqualsEqualsToken;
  if (condition.operatorToken.kind !== expected) return false;
  return [
    [condition.left, condition.right],
    [condition.right, condition.left],
  ].some(([key, literal]) => isSubject(key) && ts.isStringLiteralLike(literal) && literal.text === part);
}

export { filenameValidation, excludedFilenameParts, excludesFilenamePart, onlyRegexCalls, unmodifiedListInitializer };
