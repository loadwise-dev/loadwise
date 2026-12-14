// Demand-driven backward taint: a rule finds a sink, then asks whether the sink argument traces to
// request data. The interface is frozen (security design section 2.1); rule groups depend on
// exactly these three functions.
import { stripExpression as strip } from '../bindings.js';
import {
  oneLine,
  eitherField,
  step,
  propertyName,
  declarationOf,
  promiseOfThenCallback,
  arrayOfElementCallback,
  partOf,
  callerHopLimit,
  isTraced,
  publicTrace,
} from './trace-nodes.js';
import { ts } from '../../shared/analysis/compiler.js';
import { constInitializer, importedMember, staticMemberName } from '../../shared/analysis/ast-semantics.js';
import { parameterSource, h3SourceCall } from './sources.js';
import { archiveParameter, archiveLoopEntry } from './archive-sources.js';
import { propagation } from './propagate.js';
import {
  isNumericCall,
  isPrunedType,
  isGuarded,
  stringIsSafe,
  isRegexEscape,
  isLdapFilterEscape,
  isLdapFilterTag,
} from './sanitizers.js';
import { schemaCall, schemaShape } from './validators.js';
import { createSummaries } from './summaries.js';
import type { TaintSummaryEngine } from './summaries.js';
import { recordTaintLimit } from './limits.js';
import { createShapeFlows } from './shape-flows.js';
import { assignmentsTo, conditionalAllowlistBranches, fieldWritesTo, alwaysOverwrites } from './guards.js';
import { boundField, fieldOf, isSanitizingCall, maxLabelLength, objectField, resolveBinary } from './field-access.js';
import type { ResolveNext } from './field-access.js';
import { createUrlControl, isUrlConstructor } from './url-parts.js';
import { hasFixedH3Url } from './h3-url-rewrite.js';
import {
  argumentsRecord,
  assignmentInput,
  type BindingWrite,
  bindingPath,
  bindingWritesBefore,
  collectRestArguments,
  restProjection,
  selectedBindingDefault,
  parameterInput,
  writesAfter,
} from './binding-inputs.js';
import { createResolutionCache } from './resolution-cache.js';
import {
  enclosesWithoutCallback,
  escapedBefore,
  isNullRecordCall,
  loopCarriedBeforeInitializer,
  objectLiteralResult,
  overwrittenBeforeReadInLoop,
  updateField,
} from './record-writes.js';
import type {
  BinaryExpression,
  BindingElement,
  CallExpression,
  ElementAccessExpression,
  Expression,
  Identifier,
  Node,
  ParameterDeclaration,
  PropertyAccessExpression,
  VariableDeclaration,
} from 'typescript';
import type {
  ParameterSource,
  ProgramAdapter,
  SinkKind,
  TaintApi,
  TaintParameterModel,
  TaintResult,
  TaintState,
  Trace,
} from '../../shared/types.js';
import type { Propagation } from '../types/propagation.js';
import type { SchemaCall } from '../types/schema-call.js';

const sinkKinds = new Set<string>([
  'sql',
  'nosql',
  'ldap',
  'shell',
  'executable',
  'code',
  'regex',
  'regex-subject',
  'url',
  'redirect',
  'path',
  'xpath',
  'archive-path',
  'html',
  'header',
  'proto-key',
  'mass-assignment',
  'template',
  'trust-boundary',
]);
// Summaries are cut at the caller hop limit, so a different limit needs its own summaries.
const summariesByProgram = new WeakMap<ProgramAdapter, { summaries: TaintSummaryEngine; maxHops: number }>();

function summariesOf(program: ProgramAdapter, maxHops: number): TaintSummaryEngine {
  const cached = summariesByProgram.get(program);
  if (cached?.maxHops === maxHops) return cached.summaries;
  const summaries = createSummaries(program);
  summariesByProgram.set(program, { summaries, maxHops });
  return summaries;
}

// Internal results: { taint } for a tainted value, { container } for a request object whose listed
// fields are tainted, or { parameter: index } for the symbolic parameter of a return summary. Each
// carries steps and hops.
const taintByProgram = new WeakMap<ProgramAdapter, { api: TaintApi; maxHops: number }>();

function createTaint(program: ProgramAdapter): TaintApi {
  const maxHops = callerHopLimit();
  const cached = taintByProgram.get(program);
  if (cached?.maxHops === maxHops) return cached.api;
  const checker = program.getTypeChecker();
  const summaries = summariesOf(program, maxHops);
  const resolveCached = createResolutionCache(
    (expression, state) => (isPrunedType(expression, checker) ? undefined : resolveExpression(expression, state)),
    summaries.incompleteEvents,
    summaries.summaryDepth,
  );
  const shapes = createShapeFlows({ checker, summaries, resolve, step });

  function source(taint: TaintResult['taint'], label: string, node: Node, hops: number): TaintResult {
    return { taint, label: oneLine(label, maxLabelLength), sourceNode: node, hops, steps: [step(node)] };
  }

  function archiveSource(found: ParameterSource | undefined, node: Node, hops: number): TaintResult | undefined {
    if (!found) return;
    return { ...found, ...source(found.taint, found.label, node, hops), sourceKind: 'archive-entry' };
  }

  function withStep(result: TaintResult | undefined, node: Node): TaintResult | undefined {
    return result && { ...result, steps: [...result.steps, step(node)] };
  }

  function first(nodes: readonly Expression[], resolveNode: ResolveNext, keepWhole?: boolean): TaintResult | undefined {
    for (const node of nodes) {
      const result = partOf(resolveNode(node), keepWhole);
      if (result) return result;
    }
  }

  function resolve(node: Expression | undefined, state: TaintState): TaintResult | undefined {
    const expression = strip(node);
    return expression && resolveCached(expression, state);
  }

  function isEscapingTag(expression: Expression, kind: SinkKind) {
    if (kind === 'ldap') return isLdapFilterTag(expression, checker);
    if (kind !== 'html' && kind !== 'sql') return false;
    const tag = importedMember(expression, checker);
    if (kind === 'html') return tag?.module === 'hono/html' && tag.exported === 'html';
    return tag?.exported === 'sql' && ['drizzle-orm', 'kysely', '@prisma/client'].includes(tag.module);
  }

  function resolveExpression(expression: Expression, state: TaintState): TaintResult | undefined {
    const next: ResolveNext = (node) => resolve(node, state);
    if (ts.isTemplateExpression(expression)) {
      if (stringIsSafe(state.sinkKind)) return;
      return first(
        expression.templateSpans.map((span) => span.expression),
        next,
      );
    }
    if (ts.isTaggedTemplateExpression(expression)) {
      if (isEscapingTag(expression.tag, state.sinkKind)) return;
      return next(expression.template);
    }
    if (ts.isBinaryExpression(expression)) return resolveBinary(expression, next, first);
    if (ts.isConditionalExpression(expression)) {
      return first(conditionalAllowlistBranches(expression, checker, state.sinkKind), next, true);
    }
    if (ts.isPropertyAccessExpression(expression) || ts.isElementAccessExpression(expression))
      return resolveAccess(expression, next, state);
    if (ts.isIdentifier(expression)) return resolveIdentifier(expression, state);
    if (ts.isCallExpression(expression)) return resolveCall(expression, state);
    if (ts.isNewExpression(expression)) {
      const constructor = strip(expression.expression);
      if (isUrlConstructor(constructor, checker)) return first(expression.arguments ?? [], next);
      if (isUrlConstructor(constructor, checker, 'URLSearchParams')) return partOf(next(expression.arguments?.[0]));
      return;
    }
    if (ts.isObjectLiteralExpression(expression)) return objectLiteralResult(expression, next);
    if (ts.isArrayLiteralExpression(expression)) return first(expression.elements, next);
    if (ts.isSpreadElement(expression)) return next(expression.expression);
  }

  function resolveAccess(
    expression: PropertyAccessExpression | ElementAccessExpression,
    next: ResolveNext,
    state: TaintState,
  ): TaintResult | undefined {
    const name = propertyName(expression);
    if (name === 'length') return;
    if (isGuarded(expression, expression, checker, state.sinkKind)) return;
    const accessed = ts.isPropertyAccessExpression(expression) && shapes.resolveAccessor(expression, state);
    if (accessed) return accessed;
    const receiver = next(expression.expression);
    if (!receiver) return;
    if (receiver.wrapper) return withStep(fieldOf(receiver, name, state.sinkKind, program), expression);
    if (receiver.objectFields) return withStep(objectField(receiver, name), expression);
    if (receiver.container) {
      const field =
        name === undefined || /^\d+$/.test(name) ? receiver.container.element : receiver.container.fields?.[name];
      if (!field) return;
      const label = expression.getText();
      if (field.taint)
        return {
          ...source(field.taint, label, expression, receiver.hops),
          sourceKind: receiver.sourceKind,
          steps: [...receiver.steps, step(expression)],
        };
      return { ...receiver, container: field, label };
    }
    // `req.body` read as `req.body.name`, `@Body() dto` read as `@Body() dto.name`.
    const receiverText = strip(expression.expression).getText();
    const field = fieldOf(receiver, name, state.sinkKind, program);
    if (!field || !receiver.label) return field;
    if (receiver.label.endsWith(receiverText)) {
      const label = oneLine(receiver.label.slice(0, -receiverText.length) + expression.getText(), maxLabelLength);
      return { ...field, label };
    }
    if (!receiver.hops) return field;
    const suffix = expression.getText().slice(expression.expression.getText().length);
    return withStep({ ...field, label: oneLine(receiver.label + suffix, maxLabelLength) }, expression);
  }

  function resolveIdentifier(identifier: Identifier, state: TaintState): TaintResult | undefined {
    const declaration = declarationOf(identifier, checker);
    if (!declaration) return;
    if (
      (ts.isParameter(declaration) || ts.isVariableDeclaration(declaration) || ts.isBindingElement(declaration)) &&
      isGuarded(identifier, identifier, checker, state.sinkKind)
    )
      return;
    if (ts.isParameter(declaration)) return resolveParameter(declaration, state);
    if (
      ts.isBindingElement(declaration) ||
      (ts.isVariableDeclaration(declaration) && !(declaration.parent.flags & ts.NodeFlags.Const))
    ) {
      const writes = bindingWritesBefore(declaration, identifier, checker);
      if (writes) {
        const bound = resolveBindingWrites(writes.inputs, state);
        if (ts.isBindingElement(declaration)) return bound;
        const { last } = writes;
        const fields = withFieldWrites(
          bound,
          declaration,
          identifier,
          state,
          (write) => !last || writesAfter(write, last, identifier),
        );
        return shapes.withAppends(fields, declaration, identifier, state, last?.right);
      }
    }
    if (ts.isBindingElement(declaration)) return resolveBinding(declaration, state);
    if (ts.isVariableDeclaration(declaration)) return resolveVariable(declaration, identifier, state);
  }

  function resolveBindingWrites(
    writes: NonNullable<ReturnType<typeof bindingWritesBefore>>['inputs'],
    state: TaintState,
  ) {
    let reachable: TaintResult | undefined;
    for (const write of writes) {
      const traced = 'kind' in write ? traceDeclaration(write) : traceWrite(write);
      if (traced) reachable = eitherField(reachable, traced);
    }
    return reachable;
    function traceDeclaration(declaration: BindingElement | VariableDeclaration) {
      if (ts.isBindingElement(declaration)) return resolveBinding(declaration, state);
      const { initializer } = declaration;
      return withStep(initializer ? resolve(initializer, state) : resolveLoopVariable(declaration, state), declaration);
    }
    function traceWrite(write: BindingWrite) {
      const { value, names } = assignmentInput(write);
      return projectBinding(resolve(value, state), names, write.assignment, state);
    }
  }

  function resolveParameter(parameter: ParameterDeclaration, state: TaintState): TaintResult | undefined {
    const fn = parameter.parent;
    const index = fn.parameters.indexOf(parameter);
    if (state.summary)
      return state.summary.fn === fn && state.summary.index === index
        ? { parameter: index, steps: [], hops: 0 }
        : undefined;
    if (state.closure === fn) return;
    if (state.sinkKind === 'archive-path') {
      const archive = archiveSource(archiveParameter(parameter, checker), parameter, state.hops);
      if (archive) return archive;
    }
    const settled = index === 0 && promiseOfThenCallback(fn);
    if (settled) return withStep(resolve(settled, state), parameter);
    const array = arrayOfElementCallback(fn, index, checker);
    if (array) return withStep(elementOf(resolve(array, state)), parameter);
    const model = state.parameterModel;
    if (model?.declaration === parameter)
      return {
        container: model.container,
        label: parameter.name.getText(),
        hops: state.hops,
        steps: [step(parameter)],
      };
    const found = state.sinkKind === 'archive-path' ? undefined : parameterSource(parameter, checker, state.sinkKind);
    if (found === null) return;
    if (found?.container)
      return { container: found.container, label: found.label, hops: state.hops, steps: [step(parameter)] };
    // A whole Nest parameter keeps its declaration, so fields its DTO class validates can be pruned
    // on access.
    if (found) return { ...source(found.taint, found.label, parameter, state.hops), dto: parameter };
    return parameterFromCalls(parameter, index, state);
  }

  function parameterFromCalls(
    parameter: ParameterDeclaration,
    index: number,
    state: TaintState,
  ): TaintResult | undefined {
    const fn = parameter.parent;
    if (state.hops >= maxHops) {
      if (summaries.hasNamedCalls(fn)) recordTaintLimit(program, 'callDepth', parameter);
      return;
    }
    const nextState = { ...state, hops: state.hops + 1 };
    const restFields = new Map<string, TaintResult>();
    let pinned = state.defaultCall;
    while (pinned && pinned.fn !== fn) pinned = pinned.outer;
    const calls = pinned ? [pinned.call] : summaries.callSites(fn);
    for (const call of calls) {
      if (parameter.dotDotDotToken) {
        collectRestArguments(call, index, restFields, (item) => withStep(partOf(resolve(item, nextState), true), call));
        continue;
      }
      const input = parameterInput(parameter, call.arguments?.[index], call, checker);
      const result = resolve(
        input,
        input && input === parameter.initializer
          ? { ...nextState, defaultCall: { fn, call, outer: state.defaultCall } }
          : nextState,
      );
      if (result?.taint || result?.container || result?.sourceKind === 'archive-entry')
        return { ...result, steps: [...result.steps, step(call), step(parameter)] };
    }
    return withStep(argumentsRecord(restFields), parameter);
  }

  // `const { body: { name } } = req`: the property path below the bound value, outermost first.
  function resolveBinding(element: BindingElement, state: TaintState): TaintResult | undefined {
    const fallback = selectedBindingDefault(element, checker);
    if (fallback) return withStep(resolve(fallback, state), element);
    const { current, names } = bindingPath(element);
    let result: TaintResult | undefined;
    if (ts.isParameter(current)) result = resolveParameter(current, state);
    else if (ts.isVariableDeclaration(current) && current.initializer) result = resolve(current.initializer, state);
    else if (ts.isVariableDeclaration(current)) result = resolveLoopVariable(current, state);
    return projectBinding(result, names, element, state);
  }

  function projectBinding(
    result: TaintResult | undefined,
    names: BindingWrite['path'],
    element: BindingElement | BinaryExpression,
    state: TaintState,
  ): TaintResult | undefined {
    for (const name of names) {
      if (!result) return;
      if (typeof name === 'number' || name instanceof Set) {
        result = restProjection(result, name);
        continue;
      }
      if (result.container) {
        const field =
          name === undefined || /^\d+$/.test(name) ? result.container.element : result.container.fields?.[name];
        if (!field) return;
        result = field.taint
          ? {
              ...source(
                field.taint,
                (ts.isBindingElement(element) ? element.name : element.left).getText(),
                element,
                result.hops,
              ),
              sourceKind: result.sourceKind,
              steps: [...result.steps, step(element)],
            }
          : { ...result, container: field };
      } else if (result.objectFields && !result.wrapper) result = objectField(result, name);
      else result = boundField(result, name, state.sinkKind, program);
    }
    return withStep(result, element);
  }

  // `for (const item of items)`: an element of the iterated value.
  function resolveLoopVariable(declaration: VariableDeclaration, state: TaintState): TaintResult | undefined {
    const loop = declaration.parent.parent;
    if (!ts.isForOfStatement(loop) && !ts.isForInStatement(loop)) return;
    if (state.sinkKind === 'archive-path') {
      const archive = archiveSource(archiveLoopEntry(declaration, checker), declaration, state.hops);
      if (archive) return archive;
    }
    return elementOf(resolve(loop.expression, state));
  }

  // One element of an iterated value.
  function elementOf(iterated: TaintResult | undefined): TaintResult | undefined {
    if (iterated?.container) {
      const element = iterated.container.element;
      return element && { container: element, label: iterated.label, hops: iterated.hops, steps: iterated.steps };
    }
    return partOf(iterated);
  }

  function resolveVariable(
    declaration: VariableDeclaration,
    identifier: Identifier,
    state: TaintState,
  ): TaintResult | undefined {
    if (!declaration.initializer) {
      const loop = resolveLoopVariable(declaration, state);
      if (loop || declaration.parent.flags & ts.NodeFlags.Const) return withStep(loop, declaration);
    } else {
      const fields = withFieldWrites(resolve(declaration.initializer, state), declaration, identifier, state);
      const initial = shapes.withAppends(fields, declaration, identifier, state);
      if (declaration.parent.flags & ts.NodeFlags.Const) return withStep(initial, declaration);
      if (initial?.objectFields) return withStep(withLaterFields(initial, declaration, identifier, state), declaration);
      if (initial) return withStep(initial, declaration);
    }
    // `let` and `var`: any write in the same function can taint the variable.
    const scope = ts.findAncestor(declaration, (node: Node) => ts.isFunctionLike(node) || ts.isSourceFile(node));
    if (!scope) return;
    for (const assignment of assignmentsTo(declaration, scope, checker)) {
      if (assignment.left === identifier) continue;
      const assigned = withStep(partOf(resolve(assignment.right, state), true), assignment);
      if (assigned) return assigned;
    }
  }

  // A `let` object literal that is later reassigned another literal: a field is tainted when any
  // write that can reach the use taints it.
  function withLaterFields(
    initial: TaintResult,
    declaration: VariableDeclaration,
    identifier: Identifier,
    state: TaintState,
  ): TaintResult | undefined {
    const scope = ts.findAncestor(declaration, (node: Node) => ts.isFunctionLike(node) || ts.isSourceFile(node));
    if (!scope || !initial.objectFields) return initial;
    let result = initial;
    for (const assignment of assignmentsTo(declaration, scope, checker)) {
      if (assignment.left === identifier) continue;
      const assigned = partOf(resolve(assignment.right, state), true);
      if (assigned && !assigned.objectFields) return withStep(assigned, assignment);
      if (assigned) result = eitherField(result, assigned);
    }
    return result;
  }

  // `const record = {}; record.name = req.body.name`: the literal is not the whole value once a field
  // is written, so each tainted write adds its field. A tainted computed-key write taints every
  // field. A value tainted as a whole already covers every field.
  function withFieldWrites(
    initial: TaintResult | undefined,
    declaration: VariableDeclaration,
    use: Identifier,
    state: TaintState,
    reaches?: (assignment: BinaryExpression) => boolean,
  ): TaintResult | undefined {
    if (initial && !initial.objectFields) return initial;
    const initializer = strip(declaration.initializer);
    if (!initializer || (!ts.isObjectLiteralExpression(initializer) && !isNullRecordCall(initializer, checker)))
      return initial;
    const scope = ts.findAncestor(declaration, (node: Node) => ts.isFunctionLike(node) || ts.isSourceFile(node));
    if (!scope) return initial;
    let escaped: boolean | undefined;
    const mayEscape = () => (escaped ??= escapedBefore(declaration, scope, use, checker));
    let result = initial;
    if (result?.unknownObjectField && result.cleanObjectFields?.size && mayEscape())
      result = { ...result, cleanObjectFields: undefined };
    const writes = fieldWritesTo(declaration, scope, checker);
    for (const { path, assignment } of writes) {
      if (reaches && !reaches(assignment)) continue;
      const sequential = alwaysOverwrites(assignment, declaration);
      const loopCarried = loopCarriedBeforeInitializer(declaration, assignment, use);
      if (loopCarried && overwrittenBeforeReadInLoop(writes, { path, assignment }, declaration, use)) continue;
      if (
        sequential &&
        assignment.pos >= use.end &&
        enclosesWithoutCallback(assignment.parent.parent, use) &&
        !loopCarried
      )
        continue;
      const written = withStep(partOf(resolve(assignment.right, state), true), assignment);
      // A loop-carried write after the read still runs before the next iteration's read, so a later
      // unconditional overwrite replaces it.
      const replace =
        sequential && (assignment.end <= use.pos || loopCarried) && (written !== undefined || !mayEscape());
      if (!written && !replace) continue;
      result = updateField(result, path, written, replace);
    }
    return result;
  }

  function isSearchParams(expression: Expression): boolean {
    let value = strip(expression);
    const seen = new Set<Expression>();
    while (ts.isIdentifier(value) && !seen.has(value)) {
      seen.add(value);
      const initializer = constInitializer(value, checker);
      if (!initializer) return false;
      value = initializer;
    }
    if (ts.isNewExpression(value)) return isUrlConstructor(strip(value.expression), checker, 'URLSearchParams');
    return staticMemberName(value) === 'searchParams';
  }

  function resolveCall(call: CallExpression, state: TaintState): TaintResult | undefined {
    if (isNumericCall(call, checker)) return;
    if (state.sinkKind === 'regex' && isRegexEscape(call, checker)) return;
    if (state.sinkKind === 'ldap' && isLdapFilterEscape(call, checker)) return;
    const callee = strip(call.expression);
    if (ts.isPropertyAccessExpression(callee)) {
      const receiver = resolve(callee.expression, state);
      const returned = receiver?.container?.calls?.[callee.name.text];
      if (receiver && returned)
        return {
          ...source(returned.taint, call.getText(), call, receiver.hops),
          steps: [...receiver.steps, step(call)],
        };
      if (receiver && ['get', 'getAll'].includes(callee.name.text) && isSearchParams(callee.expression))
        return partOf(receiver);
    }
    const h3 = h3SourceCall(call, checker);
    if (h3?.container)
      return { container: h3.container, label: h3.label, sourceNode: call, hops: state.hops, steps: [step(call)] };
    if (h3) return { ...source(h3.taint, h3.label, call, state.hops), steps: [step(call)] };
    const validated = schemaCall(call, checker);
    if (validated) return resolveValidated(call, validated, state);
    if (isSanitizingCall(call, state.sinkKind, program)) return;
    const propagated = propagation(call, checker);
    if (propagated) return resolvePropagation(call, callee, propagated, state);
    const fn = summaries.localCallee(call);
    if (!fn) return;
    // Inside a return summary the nested lookup is bounded by the summaries' own cycle guard and
    // depth limit.
    const indexes = summaries.returnSummary(fn, state.sinkKind, (expression: Expression, index: number) =>
      Boolean(resolve(expression, { sinkKind: state.sinkKind, hops: 0, summary: { fn, index } })),
    );
    for (const index of indexes) {
      const argument = call.arguments[index];
      const result = argument && partOf(resolve(argument, state), true);
      if (result) return withStep(result, call);
    }
    if (state.summary) return;
    return shapes.resolveCaptured(call, fn, state);
  }

  // A schema that only admits numbers, booleans, dates, fixed values or a closed alphabet returns
  // clean data. A recognized parser with an open or unknown output retains its input provenance.
  function resolveValidated(
    call: CallExpression,
    { input, schema, wrapper }: SchemaCall,
    state: TaintState,
  ): TaintResult | undefined {
    const shape = schema && schemaShape(schema, checker, 0, state.sinkKind);
    if (shape?.kind === 'closed' || !input) return;
    if (state.sinkKind === 'mass-assignment' && shape?.kind === 'object' && shape.keepsUnknownFields === false) return;
    const result = partOf(resolve(input, state) ?? resolve(shape?.fallback, state), true);
    return result && withStep({ ...result, schema: shape, wrapper, dto: undefined }, call);
  }

  function resolvePropagation(
    call: CallExpression,
    callee: Expression,
    { from, name, stringResult, argumentSources }: Propagation,
    state: TaintState,
  ): TaintResult | undefined {
    if (stringIsSafe(state.sinkKind) && (name === 'String' || stringResult)) return;
    if (from === 'receiver') {
      if (!ts.isPropertyAccessExpression(callee)) return;
      const receiverResult = partOf(resolve(callee.expression, state));
      if (receiverResult) return receiverResult;
      if (argumentSources === 'all') return first(call.arguments, (node) => resolve(node, state));
      if (typeof argumentSources === 'number') {
        const argument = call.arguments[argumentSources];
        return argument ? partOf(resolve(argument, state)) : undefined;
      }
      return;
    }
    const keepWhole = from === 'keep' || from === 'keep-any';
    const inputs = from === 'any' || from === 'keep-any' ? call.arguments : call.arguments.slice(0, 1);
    return first(inputs, (node) => resolve(node, state), keepWhole);
  }

  function trace(expression: Expression, sinkKind: SinkKind, parameterModel?: TaintParameterModel): Trace | undefined {
    if (!sinkKinds.has(sinkKind)) throw new Error('Unknown sink kind: ' + sinkKind);
    let result = resolve(expression, { sinkKind, hops: 0, parameterModel });
    // Promote the object only at a URL boundary so unlisted properties still use the field model.
    if (result?.container?.urlTarget && (sinkKind === 'url' || sinkKind === 'redirect')) {
      if (hasFixedH3Url(expression, result.sourceNode, checker)) return;
      result = { ...result, taint: 'scalar' };
    }
    return isTraced(result) ? publicTrace(result, strip(expression), checker) : undefined;
  }

  function isUntracedParameter(expression: Expression): boolean {
    let node: Expression | undefined = strip(expression);
    const visited = new Set<Node>();
    while (node && ts.isIdentifier(node) && !visited.has(node)) {
      visited.add(node);
      const declaration = declarationOf(node, checker);
      if (!declaration) return false;
      if (ts.isParameter(declaration)) {
        return parameterSource(declaration, checker) === undefined && !resolve(node, { sinkKind: 'code', hops: 0 });
      }
      node =
        ts.isVariableDeclaration(declaration) && declaration.parent.flags & ts.NodeFlags.Const
          ? strip(declaration.initializer)
          : undefined;
    }
    return false;
  }

  const api: TaintApi = { trace, isUntracedParameter, urlControl: createUrlControl(checker, trace, strip) };
  taintByProgram.set(program, { api, maxHops });
  return api;
}

export { createTaint };
