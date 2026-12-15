// Calls that carry taint from an input to their result (design section 2.3). Any call not listed
// here, and not a project-local function with a return summary, returns a clean value:
// under-tainting is the precision lever.
import { isDefaultLibrary, ts } from '../../shared/analysis/compiler.js';
import { importedFrom } from '../bindings.js';
import { couldBeString, isNumericCall, isNumericFunction } from './sanitizers.js';
import { isBuiltinReference } from './guards.js';
import type {
  ArrowFunction,
  CallExpression,
  Expression,
  FunctionExpression,
  Identifier,
  Node,
  PropertyAccessExpression,
} from 'typescript';
import type { CheckerAdapter } from '../../shared/types.js';
import type { Propagation, PropagationSource } from '../types/propagation.js';
import { isGlobalIdentifier } from '../../shared/analysis/ast-helpers.js';

// For a string receiver these operations return a string or split it into an array of strings.
const stringResultMethods = [
  'toString',
  'trim',
  'trimStart',
  'trimEnd',
  'toLowerCase',
  'toUpperCase',
  'toLocaleLowerCase',
  'toLocaleUpperCase',
  'normalize',
  'charAt',
  'repeat',
  'slice',
  'substring',
  'substr',
  'split',
  'replace',
  'replaceAll',
  'padStart',
  'padEnd',
];

// `value.trim()`: the result carries the receiver's taint.
const receiverMethods = new Set([
  ...stringResultMethods,
  'valueOf',
  'join',
  'concat',
  'map',
  'filter',
  'find',
  'findLast',
  'toReversed',
  'toSpliced',
  'sort',
  'reverse',
  'match',
  'matchAll',
  'at',
  'flat',
  'flatMap',
  'splice',
  'toSorted',
  'with',
  'shift',
  'pop',
]);
const stringResultMethodNames = new Set(stringResultMethods);

// Global functions whose result carries their first argument's taint. `String` is a sanitizer for
// NoSQL filters.
const globalFunctions = new Map<string, PropagationSource>([
  ['String', 'first'],
  ['decodeURI', 'first'],
  ['decodeURIComponent', 'first'],
  ['encodeURI', 'first'],
  ['encodeURIComponent', 'first'],
  ['atob', 'first'],
  ['btoa', 'first'],
  ['escape', 'first'],
  ['unescape', 'first'],
  ['structuredClone', 'keep'],
]);

// Module or global namespaces: exported function -> 'first' (argument 0), 'any' (any argument), or
// 'keep' (argument 0 with its `whole` flag kept, for copies of the whole object).
const namespaceFunctions: Record<string, Record<string, PropagationSource>> = {
  // Parsing a whole body yields a whole object, which a Mongo filter can take as operators.
  globalThis: { structuredClone: 'keep' },
  JSON: { parse: 'keep', stringify: 'first' },
  Buffer: { from: 'first', concat: 'first' },
  Promise: { resolve: 'keep', all: 'first', allSettled: 'first', race: 'first', any: 'first' },
  Array: { from: 'first' },
  Object: {
    assign: 'keep-any',
    freeze: 'keep',
    seal: 'keep',
    fromEntries: 'first',
    entries: 'first',
    keys: 'first',
    values: 'first',
  },
  path: { join: 'any', resolve: 'any', normalize: 'first' },
  url: { parse: 'first', resolve: 'any' },
  querystring: { parse: 'keep' },
  qs: { parse: 'keep' },
  yaml: { parse: 'keep' },
  lodash: { get: 'first', pick: 'first', omit: 'keep', clone: 'keep', cloneDeep: 'keep' },
};
const globalNamespaces = new Set(['JSON', 'Buffer', 'Object', 'Promise', 'Array', 'globalThis']);

// `ids.map(() => '?')` or `ids.map((_, i) => '$' + (i + 1))`: the result is built without reading
// the element. The third parameter is the whole array, so reading it reads the elements too. Any
// identifier with such a name counts as a read, shadowed or not, so the answer errs towards
// propagating.
function ignoresElement(callback: Expression | undefined): boolean {
  const fn = callback && ts.skipOuterExpressions(callback);
  if (!fn || !(ts.isArrowFunction(fn) || ts.isFunctionExpression(fn))) return false;
  const [element, , array] = fn.parameters;
  if (ts.isFunctionExpression(fn) && /\barguments\b/.test(fn.body.getText())) return false;
  if (!element) return true;
  const elementNames = [element, array].filter((parameter) => parameter !== undefined);
  if (!elementNames.every((parameter) => ts.isIdentifier(parameter.name))) return false;
  const names = new Set(elementNames.map((parameter) => parameter.name.getText()));
  return !(function reads(node: Node): boolean | undefined {
    return (ts.isIdentifier(node) && names.has(node.text)) || ts.forEachChild(node, reads);
  })(fn.body);
}

const numberChecks = new Set(['isInteger', 'isSafeInteger', 'isFinite']);

function callbackFunction(callback: Expression | undefined): ArrowFunction | FunctionExpression | undefined {
  const fn = callback && ts.skipOuterExpressions(callback);
  return fn && (ts.isArrowFunction(fn) || ts.isFunctionExpression(fn)) ? fn : undefined;
}

// The one expression a callback returns: its expression body or its lone `return`.
function returnedExpression(fn: ArrowFunction | FunctionExpression): Expression | undefined {
  if (!ts.isBlock(fn.body)) return ts.skipOuterExpressions(fn.body);
  const [statement] = fn.body.statements;
  if (fn.body.statements.length !== 1 || !ts.isReturnStatement(statement) || !statement.expression) return;
  return ts.skipOuterExpressions(statement.expression);
}

// `ids.map(Number)` or `ids.map((id) => parseInt(id, 10))`: every element becomes a number.
function mapsToNumbers(callback: Expression | undefined, checker: CheckerAdapter): boolean {
  if (!callback) return false;
  if (isNumericFunction(callback, checker)) return true;
  const fn = callbackFunction(callback);
  const returned = fn && returnedExpression(fn);
  return !!returned && ts.isCallExpression(returned) && isNumericCall(returned, checker);
}

function isNumberCheck(expression: Expression, checker: CheckerAdapter): boolean {
  const callee = ts.skipOuterExpressions(expression);
  return (
    ts.isPropertyAccessExpression(callee) &&
    ts.isIdentifier(callee.expression) &&
    callee.expression.text === 'Number' &&
    numberChecks.has(callee.name.text) &&
    isBuiltinReference(callee.expression, checker)
  );
}

// `typeof element === 'number'` in either operand order.
function isNumberTypeof(value: Expression, isElement: (node: Expression) => boolean): boolean {
  if (!ts.isBinaryExpression(value)) return false;
  const operator = value.operatorToken.kind;
  if (operator !== ts.SyntaxKind.EqualsEqualsEqualsToken && operator !== ts.SyntaxKind.EqualsEqualsToken) return false;
  return [
    [value.left, value.right],
    [value.right, value.left],
  ].some(([operand, other]) => {
    const typeOf = ts.skipOuterExpressions(operand);
    const result = ts.skipOuterExpressions(other);
    return (
      ts.isTypeOfExpression(typeOf) &&
      isElement(typeOf.expression) &&
      ts.isStringLiteralLike(result) &&
      result.text === 'number'
    );
  });
}

// `ids.filter(Number.isInteger)` or `ids.filter((id) => typeof id === 'number')`: only numbers
// remain.
function keepsOnlyNumbers(callback: Expression | undefined, checker: CheckerAdapter): boolean {
  if (!callback) return false;
  if (isNumberCheck(callback, checker)) return true;
  const fn = callbackFunction(callback);
  if (!fn || fn.asteriskToken || fn.modifiers?.some((modifier) => modifier.kind === ts.SyntaxKind.AsyncKeyword))
    return false;
  const element = fn.parameters[0]?.name;
  const returned = returnedExpression(fn);
  if (!element || !ts.isIdentifier(element) || !returned) return false;
  const elementSymbol = checker.getSymbolAtLocation(element);
  const isElement = (node: Expression) => {
    const value = ts.skipOuterExpressions(node);
    return ts.isIdentifier(value) && !!elementSymbol && checker.getSymbolAtLocation(value) === elementSymbol;
  };
  if (ts.isCallExpression(returned))
    return (
      returned.arguments.length === 1 && isElement(returned.arguments[0]) && isNumberCheck(returned.expression, checker)
    );
  return isNumberTypeof(returned, isElement);
}

// Own-property lookup so inherited Object.prototype members (e.g. toString) never act as propagators.
function ownLookup<T>(record: Record<string, T> | undefined, key: string): T | undefined {
  return record && Object.prototype.hasOwnProperty.call(record, key) ? record[key] : undefined;
}

const builtinStringOwners = new Set(['String']);
const builtinRegexOwners = new Set(['RegExp']);
const builtinConcatOwners = new Set(['String', 'Array', 'ReadonlyArray']);

function isBuiltinReceiverMethod(
  callee: PropertyAccessExpression,
  owners: ReadonlySet<string>,
  checker: CheckerAdapter,
): boolean {
  const declarations = checker.getSymbolAtLocation(callee.name)?.declarations;
  if (!declarations?.length) return false;
  return declarations.every(
    (declaration) =>
      isDefaultLibrary(checker, declaration.getSourceFile()) &&
      ts.isInterfaceDeclaration(declaration.parent) &&
      owners.has(declaration.parent.name.text),
  );
}

function argumentSourcesOf(
  callee: PropertyAccessExpression,
  method: string,
  checker: CheckerAdapter,
): Propagation['argumentSources'] {
  if (method === 'concat') return isBuiltinReceiverMethod(callee, builtinConcatOwners, checker) ? 'all' : undefined;
  if (method === 'with' && isBuiltinReceiverMethod(callee, builtinConcatOwners, checker)) return 1;
  if (method === 'replace' || method === 'replaceAll')
    return isBuiltinReceiverMethod(callee, builtinStringOwners, checker) ? 1 : undefined;
  return undefined;
}

// A direct call of a global function or of a function imported from a listed module.
function functionPropagation(callee: Identifier, checker: CheckerAdapter): Propagation | undefined {
  const from = globalFunctions.get(callee.text);
  if (from && isGlobalIdentifier(callee, checker)) return { from, name: callee.text };
  const binding = importedFrom(callee, checker);
  const exported = binding?.exported;
  const mode =
    binding && exported !== undefined ? ownLookup(ownLookup(namespaceFunctions, binding.module), exported) : undefined;
  return mode ? { from: mode, name: exported } : undefined;
}

// How a call propagates: { from: 'receiver' } or { from: 'first' | 'any' | 'keep' | 'keep-any',
// name }, or undefined when it does not.
function propagation(call: CallExpression, checker: CheckerAdapter): Propagation | undefined {
  const callee = ts.skipOuterExpressions(call.expression);
  if (ts.isIdentifier(callee)) return functionPropagation(callee, checker);
  if (!ts.isPropertyAccessExpression(callee)) return;
  const method = callee.name.text;
  const receiver = ts.skipOuterExpressions(callee.expression);
  if (
    method === 'exec' &&
    (ts.isRegularExpressionLiteral(receiver) || isBuiltinReceiverMethod(callee, builtinRegexOwners, checker))
  )
    return { from: 'first', name: method };
  if (ts.isPropertyAccessExpression(receiver) && (receiver.name.text === 'posix' || receiver.name.text === 'win32')) {
    const owner = importedFrom(receiver.expression, checker);
    if (owner?.module === 'path' && (owner.exported === '*' || owner.exported === 'default')) {
      const mode = ownLookup(namespaceFunctions.path, method);
      if (mode) return { from: mode, name: method };
    }
  }
  if (ts.isIdentifier(receiver)) {
    const binding = importedFrom(receiver, checker);
    const namespace = binding
      ? (binding.exported === '*' || binding.exported === 'default') && binding.module
      : globalNamespaces.has(receiver.text) && isGlobalIdentifier(receiver, checker) && receiver.text;
    const functions = namespace ? ownLookup(namespaceFunctions, namespace) : undefined;
    if (functions) {
      const mode = ownLookup(functions, method);
      return mode ? { from: mode, name: method } : undefined;
    }
  }
  return receiverPropagation(call, callee, checker);
}

function receiverPropagation(
  call: CallExpression,
  callee: PropertyAccessExpression,
  checker: CheckerAdapter,
): Propagation | undefined {
  const method = callee.name.text;
  const [callback] = call.arguments;
  if ((method === 'map' || method === 'flatMap') && (ignoresElement(callback) || mapsToNumbers(callback, checker)))
    return;
  if (method === 'filter' && keepsOnlyNumbers(callback, checker)) return;
  if (receiverMethods.has(method)) {
    const argumentSources = argumentSourcesOf(callee, method, checker);
    return {
      from: 'receiver',
      name: method,
      stringResult:
        (stringResultMethodNames.has(method) || (method === 'concat' && argumentSources === 'all')) &&
        ((method !== 'slice' &&
          method !== 'concat' &&
          method !== 'split' &&
          couldBeString(callee.expression, checker)) ||
          isBuiltinReceiverMethod(callee, builtinStringOwners, checker)),
      ...(argumentSources !== undefined ? { argumentSources } : {}),
    };
  }
}

export { ownLookup, propagation };
