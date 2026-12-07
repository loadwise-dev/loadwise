import { isDefaultLibrary, ts } from '../../performance/engine/compiler.js';
import type { Expression, Node, VariableDeclaration } from 'typescript';
import type { CheckerAdapter } from '../../shared/types.js';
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

const readOnlyCollections = new WeakMap<
  ReadonlySet<string>,
  WeakMap<CheckerAdapter, WeakMap<VariableDeclaration, boolean>>
>();
const mapReads = new Set(['has', 'get']);
// Methods that read an array or Set. A callback method is left out: the callback receives the list.
const listReads = new Set(['includes', 'has', 'indexOf', 'lastIndexOf', 'join']);
const portableFilenameKey = /^[A-Za-z0-9_-]+(?:\.[A-Za-z0-9_-]+)*$/;
const reservedWindowsName = /^(?:CON|PRN|AUX|NUL|COM[0-9]|LPT[0-9])(?:\.|$)/i;

// A file- or block-local const whose every reference calls one of `methods`. An export, alias,
// argument or other method call could add an entry.
function onlyMethodReads(
  declaration: VariableDeclaration,
  checker: CheckerAdapter,
  methods: ReadonlySet<string>,
): boolean {
  const statement = declaration.parent.parent;
  if (!ts.isVariableStatement(statement) || !ts.isIdentifier(declaration.name)) return false;
  if (statement.modifiers?.some((modifier) => modifier.kind === ts.SyntaxKind.ExportKeyword)) return false;
  const scope = statement.parent;
  if (!ts.isBlock(scope) && !(ts.isSourceFile(scope) && ts.isExternalModule(scope))) return false;
  const { name } = declaration;
  const binding = checker.getSymbolAtLocation(name);
  if (!binding) return false;
  let byChecker = readOnlyCollections.get(methods);
  if (!byChecker) readOnlyCollections.set(methods, (byChecker = new WeakMap()));
  let cache = byChecker.get(checker);
  if (!cache) byChecker.set(checker, (cache = new WeakMap()));
  const known = cache.get(declaration);
  if (known !== undefined) return known;

  function escapes(node: Node): boolean | undefined {
    if (node !== name && ts.isIdentifier(node) && node.text === name.text) {
      const parent = node.parent;
      if (ts.isExportSpecifier(parent)) return true;
      const symbol = ts.isShorthandPropertyAssignment(parent)
        ? checker.getShorthandAssignmentValueSymbol(parent)
        : checker.getSymbolAtLocation(node);
      if (symbol === binding) {
        return !(
          ts.isPropertyAccessExpression(parent) &&
          parent.expression === node &&
          methods.has(parent.name.text) &&
          ts.isCallExpression(parent.parent) &&
          parent.parent.expression === parent
        );
      }
    }
    return ts.forEachChild(node, escapes);
  }

  const readOnly = !escapes(scope);
  cache.set(declaration, readOnly);
  return readOnly;
}

// A const array or Set allowlist that no code can add an entry to.
function onlyListReads(declaration: VariableDeclaration, checker: CheckerAdapter): boolean {
  return onlyMethodReads(declaration, checker, listReads);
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
    (!declaration || onlyMethodReads(declaration, checker, mapReads))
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

export { filenameValidation, excludedFilenameParts, excludesFilenamePart, onlyListReads, onlyRegexCalls };
