// Where a collection at a finding site comes from, so size-dependent rules can tell a table, request
// payload or file listing (`large`) from a literal or a capped slice (`bounded`) and everything else
// (`unknown`). Tracing follows local consts, destructuring and awaits, one hop into a project helper's
// returns (in this file or an imported one) and into a parameter through its callers in the program.
import { ts } from '../../shared/analysis/compiler.js';
import { hasBitFlag } from '../../shared/analysis/ast-helpers.js';
import { isHttpCall, isRequestBodyRead, isRequestPayload } from './request-sources.js';
import { calledFunction, callersOf, isFunctionWithBody, returnedExpressions } from './collection-callers.js';
import { ormList } from './collection-orm-lists.js';
import {
  enclosingIterables,
  escapes,
  isAmbient,
  isIterationCallback,
  isMutationOf,
  referencesIn,
} from './collection-additions.js';
import {
  BOUNDED_COLLECTION_REASON,
  SMALL_COLLECTION_LIMIT,
  UNKNOWN,
  bounded,
  combine,
  large,
  product,
  propertyNameText,
  smallLiteral,
  smallLiteralValue,
  stripExpression,
  sum,
  symbolOf,
} from './collection-trace.js';
import type {
  BindingElement,
  BinaryExpression,
  CallExpression,
  ElementAccessExpression,
  FunctionLikeDeclaration,
  Expression,
  Identifier,
  Node,
  ParameterDeclaration,
  VariableDeclaration,
} from 'typescript';
import type { PerformanceRuleContext } from '../../shared/types.js';
import type { RepeatDomain } from './collection-additions.js';
import type { CollectionProvenance, CollectionSize, CollectionSource, Trace, Traced } from './collection-trace.js';

const MAX_HELPER_HOPS = 1;
const MAX_PARAMETER_HOPS = 2;
const MAX_TRACE_STEPS = 60;

const passThroughArrayMethods = new Set([
  'map',
  'filter',
  'sort',
  'toSorted',
  'reverse',
  'toReversed',
  'concat',
  'entries',
  'keys',
  'values',
]);
const objectEnumerators = new Set(['entries', 'keys', 'values']);
const flatteningMethods = new Set(['flat', 'flatMap']);
const fileListingCalls = new Set(['readdir', 'readdirSync', 'glob', 'globSync', 'globby', 'fastGlob', 'fg']);
const fileReadCalls = new Set(['readFile', 'readFileSync']);
const requestDecorators = new Set(['Body', 'Query', 'Param', 'Params', 'UploadedFiles']);
const listResponseProperties = new Set([
  'data',
  'items',
  'results',
  'records',
  'rows',
  'nodes',
  'edges',
  'entries',
  'list',
]);

function memberName(callee: Expression): string | undefined {
  if (ts.isIdentifier(callee)) return callee.text;
  if (ts.isPropertyAccessExpression(callee)) return callee.name.text;
}

function helperReturns(call: CallExpression, trace: Trace): Traced | undefined {
  if (trace.helperHops >= MAX_HELPER_HOPS) return;
  const helper = calledFunction(call, (node) => symbolOf(node, trace));
  if (!helper || trace.visiting.has(helper)) return;
  const returned = returnedExpressions(helper);
  if (returned.length === 0) return;
  trace.visiting.add(helper);
  trace.helperHops++;
  const result = combine(returned.map((expression) => classify(expression, trace)));
  trace.helperHops--;
  trace.visiting.delete(helper);
  return result.size === 'unknown' ? result : { ...result, reason: `helper returns ${result.reason}` };
}

function isObjectStatic(callee: Expression, trace: Trace): string | undefined {
  if (!ts.isPropertyAccessExpression(callee) || !ts.isIdentifier(callee.expression)) return;
  if (callee.expression.text !== 'Object' && callee.expression.text !== 'Array') return;
  const symbol = trace.context.checker.getSymbolAtLocation(callee.expression);
  const declarations = symbol?.declarations ?? [];
  if (declarations.some((declaration) => !declaration.getSourceFile().isDeclarationFile)) return;
  return `${callee.expression.text}.${callee.name.text}`;
}

function classifySlice(call: CallExpression, receiver: Expression, trace: Trace): Traced {
  const [start, end] = call.arguments;
  const startSize = smallLiteralValue(start);
  if (startSize !== undefined && start && ts.isPrefixUnaryExpression(ts.skipOuterExpressions(start)) && !end)
    return bounded('.slice(-N) with small N', startSize);
  // Both bounds must be non-negative: `slice(0, -1)` keeps every item but the last.
  if (
    start &&
    end &&
    ts.isNumericLiteral(ts.skipOuterExpressions(start)) &&
    ts.isNumericLiteral(ts.skipOuterExpressions(end)) &&
    smallLiteral(end)
  )
    return bounded('.slice(0, N) with small N', smallLiteralValue(end) ?? SMALL_COLLECTION_LIMIT);
  return classify(receiver, trace);
}

function classifyStaticCall(call: CallExpression, staticName: string, trace: Trace): Traced {
  const [first] = call.arguments;
  if (!first) return UNKNOWN;
  const method = staticName.split('.')[1];
  if (staticName.startsWith('Object.') && objectEnumerators.has(method)) return classify(first, trace);
  if (staticName === 'Array.from') {
    // `Array.from({ length: n })` has n entries, which only a small literal bounds.
    const source = ts.skipOuterExpressions(first);
    if (!ts.isObjectLiteralExpression(source)) return classify(first, trace);
    const length = source.properties.find(
      (property) => ts.isPropertyAssignment(property) && propertyNameText(property.name) === 'length',
    );
    return length &&
      ts.isPropertyAssignment(length) &&
      smallLiteral(length.initializer) &&
      ts.isNumericLiteral(ts.skipOuterExpressions(length.initializer))
      ? bounded(
          'Array.from with a small literal length',
          smallLiteralValue(length.initializer) ?? SMALL_COLLECTION_LIMIT,
        )
      : UNKNOWN;
  }
  return UNKNOWN;
}

function classifyJsonCall(call: CallExpression, trace: Trace): Traced {
  const parsed = call.arguments[0] ? classify(call.arguments[0], trace) : UNKNOWN;
  return parsed.size === 'large' ? large(`parsed ${parsed.reason}`, parsed.source) : UNKNOWN;
}

function classifyMemberCall(
  call: CallExpression,
  receiver: Expression,
  name: string | undefined,
  trace: Trace,
): Traced | undefined {
  if (name === 'slice') return classifySlice(call, receiver, trace);
  if (name === 'json' || name === 'split') {
    const source = classify(receiver, trace);
    if (source.response) return source;
    return source.size === 'large' ? large(`${source.reason} parsed`, source.source) : source;
  }
  if (name && flatteningMethods.has(name)) {
    // Each item can expand into any number of entries, so only a large receiver says anything.
    const source = classify(receiver, trace);
    return source.size === 'large' ? source : UNKNOWN;
  }
  if (name && passThroughArrayMethods.has(name)) {
    const parts = [classify(receiver, trace)];
    if (name === 'concat') parts.push(...call.arguments.map((argument) => classify(argument, trace)));
    return sum(parts);
  }
}

function classifyKnownSourceCall(call: CallExpression, name: string | undefined, trace: Trace): Traced | undefined {
  const projectHelper = calledFunction(call, (node) => symbolOf(node, trace));
  // A project helper that happens to be named like a file API says nothing about its result size.
  if (!projectHelper && name && fileListingCalls.has(name)) return large('file or directory listing', 'file');
  if (!projectHelper && name && fileReadCalls.has(name)) return large('file content', 'file');
  if (isRequestBodyRead(call, trace.context.checker)) return large('request body', 'request');
  if (isHttpCall(call)) return { size: 'unknown', reason: 'HTTP response', response: true };
  return ormList(call, trace.context);
}

function classifyCall(call: CallExpression, trace: Trace): Traced {
  const callee = ts.skipOuterExpressions(call.expression);
  const staticName = isObjectStatic(callee, trace);
  if (staticName) return classifyStaticCall(call, staticName, trace);
  if (ts.isPropertyAccessExpression(callee) && ts.isIdentifier(callee.expression) && callee.expression.text === 'JSON')
    return classifyJsonCall(call, trace);
  const name = memberName(callee);
  const known = classifyKnownSourceCall(call, name, trace);
  if (known) return known;
  if (ts.isPropertyAccessExpression(callee)) {
    const member = classifyMemberCall(call, callee.expression, name, trace);
    if (member) return member;
  }
  return helperReturns(call, trace) ?? UNKNOWN;
}

function classifyProperty(container: Traced, property: string | undefined): Traced {
  if (container.response) {
    return property && listResponseProperties.has(property)
      ? large(`list response .${property}`, 'http-response')
      : { ...container, reason: 'HTTP response field' };
  }
  if (container.size === 'large') return { ...container, reason: `${container.reason}.${property ?? '[key]'}` };
  // A literal object has fixed keys, but the values under them can be any size.
  return UNKNOWN;
}

// Every repeat around `node` within its function; bounded when nothing repeats it. Nested repeats multiply.
function classifyRepeats(node: Node, boundary: Node | undefined, trace: Trace): Traced {
  const iterables = enclosingIterables(node, boundary);
  if (!iterables) return { size: 'unknown', reason: 'repeated by a while loop or callback' };
  if (iterables.length === 0) return bounded('fixed number of additions', 1);
  return product(iterables.map((iterable) => classifyIterable(iterable, trace)));
}

function classifyIterable(iterable: RepeatDomain, trace: Trace): Traced {
  return typeof iterable === 'number'
    ? bounded('counting loop over small literals', iterable)
    : classify(iterable, trace);
}

// The entries one run of `mutation` adds: each plain argument of `push(a, b)` adds one entry, a spread adds
// its whole collection, and `list = [...list, row]` adds what the new value holds beyond the old one.
function classifyAddedEntries(mutation: Node, reference: Identifier, trace: Trace): Traced {
  if (ts.isCallExpression(mutation)) {
    const callee = mutation.expression;
    // `splice(start, deleteCount, ...items)` only adds its items.
    const skipped = ts.isPropertyAccessExpression(callee) && callee.name.text === 'splice' ? 2 : 0;
    const items = mutation.arguments.slice(skipped);
    const spreads = items.filter(ts.isSpreadElement).map((spread) => classify(spread.expression, trace));
    return sum([bounded('pushed entries', items.length - spreads.length), ...spreads]);
  }
  if (!ts.isBinaryExpression(mutation) || mutation.left !== reference) return bounded('one assigned entry', 1);
  return classify(mutation.right, trace);
}

// One mutation repeated `repeats` times. `acc = [...acc, ...acc, row]` copies the accumulator twice per run,
// so its contents multiply by 2 on every repeat; that factor is kept apart and applied to the whole total.
function repeatedAddition(repeats: Traced, added: Traced): Traced {
  const copies = added.selfReferences ?? 0;
  const total = product([repeats, added]);
  if (copies < 2 || total.size !== 'bounded') return total;
  const growthFactor = copies ** (repeats.count ?? SMALL_COLLECTION_LIMIT);
  if (growthFactor > SMALL_COLLECTION_LIMIT) return { size: 'unknown', reason: 'accumulator copies itself repeatedly' };
  return { ...total, growthFactor };
}

// The initial value plus every addition, multiplied by any self-copying growth.
function withAdditions(initial: Traced, additions: readonly Traced[]): Traced {
  if (!additions.length) return initial;
  const total = sum([initial, ...additions]);
  const growthFactor = additions.reduce((factor, addition) => factor * (addition.growthFactor ?? 1), 1);
  return total.size === 'bounded' && growthFactor > 1
    ? bounded(total.reason, (total.count ?? SMALL_COLLECTION_LIMIT) * growthFactor)
    : total;
}

// Values added after the declaration: pushes and assignments contribute what they add times how often.
function classifyAdditions(declaration: VariableDeclaration | ParameterDeclaration, trace: Trace): Traced[] {
  const scope = ts.isParameter(declaration)
    ? declaration.parent
    : ts.findAncestor(declaration, (node) => ts.isFunctionLike(node) || ts.isSourceFile(node));
  if (!scope) return [];
  const additions: Traced[] = [];
  for (const reference of referencesIn(scope, declaration, trace)) {
    if (escapes(reference, trace)) {
      additions.push({ size: 'unknown', reason: 'passed to other code that may fill it' });
      continue;
    }
    const mutation = isMutationOf(reference);
    if (!mutation) continue;
    const repeats = classifyRepeats(mutation, scope, trace);
    additions.push(repeatedAddition(repeats, classifyAddedEntries(mutation, reference, trace)));
  }
  return additions;
}

function classifyVariable(declaration: VariableDeclaration, trace: Trace): Traced {
  const statement = declaration.parent.parent;
  if (ts.isForOfStatement(statement) || ts.isForInStatement(statement))
    return { size: 'unknown', reason: 'loop element' };
  // `declare const rows: Row[]` is filled outside the source, not declared empty.
  if (!declaration.initializer && isAmbient(declaration)) return { size: 'unknown', reason: 'ambient declaration' };
  const initial = declaration.initializer ? classify(declaration.initializer, trace) : bounded('declared empty', 0);
  return withAdditions(initial, classifyAdditions(declaration, trace));
}

// Element `index` of `Promise.all([...])` is the matching element of the literal.
function promiseAllElement(initializer: Expression, index: number): Expression | undefined {
  const call = stripExpression(initializer);
  if (!ts.isCallExpression(call) || !ts.isPropertyAccessExpression(call.expression)) return;
  if (call.expression.expression.getText() !== 'Promise' || call.expression.name.text !== 'all') return;
  const list = call.arguments[0] && ts.skipOuterExpressions(call.arguments[0]);
  if (list && ts.isArrayLiteralExpression(list)) return list.elements[index];
}

function classifyBinding(element: BindingElement, trace: Trace): Traced {
  const pattern = element.parent;
  const holder = pattern.parent;
  const property = ts.isObjectBindingPattern(pattern)
    ? propertyNameText(element.propertyName ?? element.name)
    : String(pattern.elements.indexOf(element));
  let source: Traced;
  if (ts.isBindingElement(holder)) source = classifyBinding(holder, trace);
  else if (ts.isVariableDeclaration(holder) && holder.initializer) {
    if (ts.isArrayBindingPattern(pattern)) {
      const element = promiseAllElement(holder.initializer, Number(property));
      if (element) return classify(element, trace);
    }
    source = classify(holder.initializer, trace);
  } else if (ts.isParameter(holder)) {
    // The callers' arguments are already read at `property`.
    return classifyParameter(holder, trace, property);
  } else return UNKNOWN;
  return classifyProperty(source, property);
}

function hasRequestDecorator(parameter: ParameterDeclaration): boolean {
  return (ts.canHaveDecorators(parameter) ? (ts.getDecorators(parameter) ?? []) : []).some((decorator) => {
    const expression = decorator.expression;
    return (
      ts.isCallExpression(expression) &&
      ts.isIdentifier(expression.expression) &&
      requestDecorators.has(expression.expression.text)
    );
  });
}

function argumentProperty(argument: Expression, property: string, trace: Trace): Traced {
  const value = ts.skipOuterExpressions(argument);
  if (ts.isObjectLiteralExpression(value)) {
    for (const member of value.properties) {
      if (ts.isPropertyAssignment(member) && propertyNameText(member.name) === property)
        return classify(member.initializer, trace);
      if (ts.isShorthandPropertyAssignment(member) && member.name.text === property)
        return classify(member.name, trace);
    }
    return UNKNOWN;
  }
  return classifyProperty(classify(argument, trace), property);
}

// Exported functions, CommonJS modules and methods (reachable through an interface or an injected
// instance) can have callers the program does not show, so their callers prove only a large size.
function callableOnlyInProgram(fn: FunctionLikeDeclaration): boolean {
  const declaration = ts.isFunctionDeclaration(fn) ? fn : fn.parent;
  if (
    !ts.isFunctionDeclaration(declaration) &&
    !(ts.isVariableDeclaration(declaration) && ts.isIdentifier(declaration.name))
  )
    return false;
  const modifierFlags = ts.getCombinedModifierFlags(declaration);
  if (hasBitFlag(modifierFlags, ts.ModifierFlags.Export) || hasBitFlag(modifierFlags, ts.ModifierFlags.Default))
    return false;
  const name = declaration.name && ts.isIdentifier(declaration.name) ? declaration.name.text : undefined;
  const source = fn.getSourceFile();
  if (!name || /\b(?:module\.)?exports\b/.test(source.text)) return false;
  return !source.statements.some(
    (statement) =>
      (ts.isExportAssignment(statement) &&
        ts.isIdentifier(statement.expression) &&
        statement.expression.text === name) ||
      (ts.isExportDeclaration(statement) &&
        !!statement.exportClause &&
        ts.isNamedExports(statement.exportClause) &&
        statement.exportClause.elements.some((element) => (element.propertyName ?? element.name).text === name)),
  );
}

function classifyParameter(parameter: ParameterDeclaration, trace: Trace, property?: string): Traced {
  if (hasRequestDecorator(parameter)) return large('request payload parameter', 'request');
  const fn = parameter.parent;
  if (!isFunctionWithBody(fn) || trace.parameterHops >= MAX_PARAMETER_HOPS)
    return { size: 'unknown', reason: 'parameter' };
  const callback = fn.parent;
  if (ts.isCallExpression(callback) && callback.arguments.some((argument) => argument === fn))
    return { size: 'unknown', reason: 'callback parameter' };
  const index = fn.parameters.indexOf(parameter);
  const callers = parameter.dotDotDotToken
    ? undefined
    : callersOf(fn, trace.context.program, (node) => symbolOf(node, trace));
  if (!callers?.length) return { size: 'unknown', reason: 'parameter without traceable callers' };
  trace.parameterHops++;
  const passed = callers.map((call) => {
    const argument = call.arguments[index];
    if (!argument) return UNKNOWN;
    return property === undefined ? classify(argument, trace) : argumentProperty(argument, property, trace);
  });
  trace.parameterHops--;
  // One caller passing a large collection is enough to make the work grow; bounded needs every caller.
  const largest = combine(passed);
  if (largest.size === 'large') return large(`a caller passes ${largest.reason}`, largest.source);
  if (largest.size !== 'bounded') return { size: 'unknown', reason: 'callers disagree' };
  if (!callableOnlyInProgram(fn)) return { size: 'unknown', reason: 'callers outside the program' };
  const passedBound = bounded('every caller passes a bounded collection', largest.count ?? SMALL_COLLECTION_LIMIT);
  // The function can fill or replace the parameter before using it: `ids.push(...payload)` or `ids = payload`.
  const additions = property === undefined ? classifyAdditions(parameter, trace) : [];
  const filled = withAdditions(passedBound, additions);
  return filled.size === 'large' ? large(`the function fills it with ${filled.reason}`, filled.source) : filled;
}

function classifyIdentifier(identifier: Identifier, trace: Trace): Traced {
  const symbol = symbolOf(identifier, trace);
  const declaration = symbol?.valueDeclaration ?? symbol?.declarations?.[0];
  if (!declaration) return UNKNOWN;
  // A collection built from itself, such as `all = [...all, item]`, grows through its other parts.
  if (trace.visiting.has(declaration)) return bounded('self reference', 0, 1);
  if (ts.isEnumDeclaration(declaration)) return bounded('enum', declaration.members.length);
  trace.visiting.add(declaration);
  let result: Traced = UNKNOWN;
  if (ts.isVariableDeclaration(declaration)) {
    if (ts.isIdentifier(declaration.name)) result = classifyVariable(declaration, trace);
  } else if (ts.isBindingElement(declaration)) result = classifyBinding(declaration, trace);
  else if (ts.isParameter(declaration)) result = classifyParameter(declaration, trace);
  trace.visiting.delete(declaration);
  return result;
}

// Element `index` of an array literal, written inline or held by an unchanged local const.
function literalElement(container: Expression, index: number, trace: Trace): Expression | undefined {
  let list = stripExpression(container);
  if (ts.isIdentifier(list)) {
    const declaration = symbolOf(list, trace)?.valueDeclaration;
    if (!declaration || !ts.isVariableDeclaration(declaration) || !declaration.initializer) return;
    if (!hasBitFlag(declaration.parent.flags, ts.NodeFlags.Const) || classifyAdditions(declaration, trace).length)
      return;
    list = stripExpression(declaration.initializer);
  }
  if (!ts.isArrayLiteralExpression(list) || list.elements.slice(0, index + 1).some(ts.isSpreadElement)) return;
  return list.elements[index];
}

function classifyElementAccess(node: ElementAccessExpression, trace: Trace): Traced {
  const key = ts.skipOuterExpressions(node.argumentExpression);
  // A literal bounds how many elements it has, not how large each element is.
  if (ts.isNumericLiteral(key)) {
    const element = literalElement(node.expression, Number(key.text), trace);
    return element ? classify(element, trace) : UNKNOWN;
  }
  return classifyProperty(classify(node.expression, trace), propertyNameText(key));
}

function classifyBinary(node: BinaryExpression, trace: Trace): Traced {
  const operator = node.operatorToken.kind;
  if (operator === ts.SyntaxKind.QuestionQuestionToken || operator === ts.SyntaxKind.BarBarToken)
    return combine([classify(node.left, trace), classify(node.right, trace)]);
  if (operator === ts.SyntaxKind.AmpersandAmpersandToken) return classify(node.right, trace);
  return UNKNOWN;
}

function classifyLiteralContainer(node: Expression, trace: Trace): Traced | undefined {
  if (ts.isArrayLiteralExpression(node)) {
    if (node.elements.length > SMALL_COLLECTION_LIMIT) return UNKNOWN;
    const spreads = node.elements.filter(ts.isSpreadElement).map((spread) => classify(spread.expression, trace));
    return sum([bounded('array literal', node.elements.length - spreads.length), ...spreads]);
  }
  if (ts.isObjectLiteralExpression(node)) {
    const spreads = node.properties.filter(ts.isSpreadAssignment).map((spread) => classify(spread.expression, trace));
    return sum([bounded('object literal', node.properties.length - spreads.length), ...spreads]);
  }
}

function classify(expression: Expression, trace: Trace): Traced {
  if (++trace.steps > MAX_TRACE_STEPS) return UNKNOWN;
  const node = stripExpression(expression);
  const container = classifyLiteralContainer(node, trace);
  if (container) return container;
  if (ts.isStringLiteralLike(node)) return bounded('literal', node.text.length);
  if (ts.isNumericLiteral(node)) return bounded('literal', 1);
  if (ts.isIdentifier(node)) return classifyIdentifier(node, trace);
  if (ts.isPropertyAccessExpression(node)) {
    // Upload middleware such as multer's `array(field, maxCount)`, `fields([{ maxCount }])` or `limits.files` caps
    // `req.files` where Loadwise does not follow it, so uploaded files are not proven unbounded.
    if (isRequestPayload(node, trace.context.checker))
      return node.name.text === 'files' ? UNKNOWN : large(`request ${node.name.text}`, 'request');
    return classifyProperty(classify(node.expression, trace), node.name.text);
  }
  if (ts.isElementAccessExpression(node)) return classifyElementAccess(node, trace);
  if (ts.isCallExpression(node)) return classifyCall(node, trace);
  if (ts.isConditionalExpression(node))
    return combine([classify(node.whenTrue, trace), classify(node.whenFalse, trace)]);
  if (ts.isBinaryExpression(node)) return classifyBinary(node, trace);
  return UNKNOWN;
}

function newTrace(context: PerformanceRuleContext): Trace {
  return { context, steps: 0, helperHops: 0, parameterHops: 0, visiting: new Set() };
}

function finish(result: Traced): CollectionProvenance {
  // Response data only counts once a list property such as `.data` or `.items` is read.
  if (result.response && result.size !== 'large')
    return { size: 'unknown', reason: 'HTTP response without a list property' };
  const { size, reason, source } = result;
  return source ? { size, reason, source } : { size, reason };
}

/** Where the collection an expression evaluates to comes from: large, bounded or unknown. */
function collectionProvenance(expression: Expression, context: PerformanceRuleContext): CollectionProvenance {
  return finish(classify(expression, newTrace(context)));
}

/**
 * The size of what repeats `node` inside its function: the loops and iteration callbacks around it.
 * Bounded when nothing repeats it; unknown under a while loop.
 */
function repeatProvenance(node: Node, context: PerformanceRuleContext): CollectionProvenance {
  const owner = ts.findAncestor(node, (ancestor) => ts.isFunctionLike(ancestor) || ts.isSourceFile(ancestor));
  return finish(classifyRepeats(node, owner, newTrace(context)));
}

/**
 * The collections the loops and iteration callbacks around `node` walk, up to the function that is
 * not itself an iteration callback. Unknown when no walked collection is found, so a repeat the
 * trace cannot see never reads as bounded.
 */
function loopDomainProvenance(node: Node, context: PerformanceRuleContext): CollectionProvenance {
  const boundary = ts.findAncestor(
    node.parent,
    (ancestor) => ts.isSourceFile(ancestor) || (ts.isFunctionLike(ancestor) && !isIterationCallback(ancestor)),
  );
  const iterables = enclosingIterables(node, boundary);
  if (!iterables?.length) return { size: 'unknown', reason: 'loop domain not traced' };
  const trace = newTrace(context);
  return finish(product(iterables.map((iterable) => classifyIterable(iterable, trace))));
}

export {
  collectionProvenance,
  loopDomainProvenance,
  repeatProvenance,
  BOUNDED_COLLECTION_REASON,
  SMALL_COLLECTION_LIMIT,
};
export type { CollectionProvenance, CollectionSize, CollectionSource };
