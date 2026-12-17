// Whether a traced sink value is covered by the sanitizers and validators `security.models`
// declares. The taint engine is left as it is: a finding is reported exactly as without the
// declarations, and this check then asks whether every traced part of the sink value passes a
// declared function. Anything it cannot follow counts as not covered, so a declaration can hide a
// finding only when no traced part of the value goes around it: a value that is decoded or
// otherwise transformed after the declared function, or held in a binding that something else
// could have changed, is not covered.
import { ts } from '../shared/analysis/compiler.js';
import { stripExpression } from './bindings.js';
import { staticAccessPath } from './pg-identifier-guards.js';
import { isOnlyRead, isPrimitiveType } from './project-model-mutations.js';
import { declaredValidatorGuard, isReassigned } from './taint/guards.js';
import { uncappedCallSites } from './taint/index.js';
import { isProjectSource } from './taint/summaries.js';
import type {
  CallExpression,
  Expression,
  Identifier,
  Node,
  ParameterDeclaration,
  VariableDeclaration,
} from 'typescript';
import type { ProgramAdapter, SinkKind, TaintApi, TaintParameterModel, Trace } from '../shared/types.js';
import type { DeclaredModel, ProjectModels } from './project-model-resolution.js';

/** The expression a trace was asked for, with the sink kind and the request evidence it was traced under. */
interface TraceOrigin {
  expression: Expression;
  sinkKind: SinkKind;
  parameterModel?: TaintParameterModel;
}

/** A declared function standing between request data and the sink, and where it does. */
interface Barrier {
  model: DeclaredModel;
  at: Node;
}

// The sink kind a rule's declarations use when it differs from the kind its trace runs under.
// `undefined` marks a rule whose trace only looks for request data, so no sanitizer kind fits it.
const ruleSinkKinds = new Map<string, SinkKind | undefined>([
  ['open-redirect', 'redirect'],
  ['weak-hash', undefined],
  ['plaintext-password-storage', undefined],
  ['webhook-body-without-verification', undefined],
]);
// The caller hops the taint engine follows by default; a barrier further away is not looked for.
const maxCallerHops = 3;
// Bounds the walk over one sink value, which follows aliases, operands and call sites.
const maxVisitedExpressions = 200;
// The aliases and accesses followed from a field read to the object or array it reads from.
const maxContainerSteps = 8;

const traceOrigins = new WeakMap<Trace, TraceOrigin>();

/** The same taint API, remembering which expression and sink kind each returned trace answers. */
function observeTaint(taint: TaintApi): TaintApi {
  return {
    ...taint,
    trace(expression, sinkKind, parameterModel) {
      const trace = taint.trace(expression, sinkKind, parameterModel);
      if (trace) traceOrigins.set(trace, { expression, sinkKind, parameterModel });
      return trace;
    },
    urlControl(expression) {
      const control = taint.urlControl(expression);
      if (control && !traceOrigins.has(control.trace)) traceOrigins.set(control.trace, { expression, sinkKind: 'url' });
      return control;
    },
  };
}

function ruleSinkKind(ruleId: string, tracedKind: SinkKind): SinkKind | undefined {
  return ruleSinkKinds.has(ruleId) ? ruleSinkKinds.get(ruleId) : tracedKind;
}

function isStableVariable(declaration: VariableDeclaration, identifier: Identifier, program: ProgramAdapter) {
  const flags = declaration.parent.flags;
  if (flags & ts.NodeFlags.Const) return true;
  if (!(flags & ts.NodeFlags.Let)) return false;
  const checker = program.getTypeChecker();
  const symbol = checker.getSymbolAtLocation(identifier);
  const scope = ts.findAncestor(declaration, (node) => ts.isFunctionLike(node) || ts.isSourceFile(node));
  return !!symbol && !!scope && !isReassigned(scope, symbol, checker);
}

// The parts a composed value is built from; undefined for syntax whose value is not followed.
function operandsOf(expression: Expression): readonly Expression[] | undefined {
  if (ts.isTemplateExpression(expression)) return expression.templateSpans.map((span) => span.expression);
  if (ts.isBinaryExpression(expression)) return [expression.left, expression.right];
  if (ts.isConditionalExpression(expression)) return [expression.whenTrue, expression.whenFalse];
  if (ts.isArrayLiteralExpression(expression))
    return expression.elements.map((element) => (ts.isSpreadElement(element) ? element.expression : element));
  if (!ts.isObjectLiteralExpression(expression)) return;
  const values: Expression[] = [];
  for (const property of expression.properties) {
    // A computed key is data of its own, which the values do not account for.
    if (property.name && ts.isComputedPropertyName(property.name)) return;
    if (ts.isPropertyAssignment(property)) values.push(property.initializer);
    else if (ts.isShorthandPropertyAssignment(property)) values.push(property.name);
    else if (ts.isSpreadAssignment(property)) values.push(property.expression);
    else return;
  }
  return values;
}

// The parts a call hands on as they are: a conversion to the same text, or pieces joined with
// constants. Every other call can decode, parse or rewrite its input (`decodeURIComponent`,
// `JSON.parse`, `new URL`, `replace`), so what was declared safe is not what comes out.
function passedThrough(call: CallExpression): readonly Expression[] | undefined {
  const callee = stripExpression(call.expression);
  const parts = call.arguments.map((argument) => (ts.isSpreadElement(argument) ? argument.expression : argument));
  if (ts.isIdentifier(callee)) return callee.text === 'String' && parts.length === 1 ? parts : undefined;
  if (!ts.isPropertyAccessExpression(callee)) return;
  const method = callee.name.text;
  if (method === 'toString' || method === 'valueOf') return parts.length ? undefined : [callee.expression];
  if (method === 'join') return parts.every(ts.isStringLiteralLike) ? [callee.expression] : undefined;
  return method === 'concat' ? [callee.expression, ...parts] : undefined;
}

// A rule may trace one piece of a composed value and report that piece alone. The sink still receives
// the whole value, so the search starts from the composition around the piece.
function composedValue(piece: Expression): Expression {
  let value = piece;
  for (;;) {
    const parent = value.parent;
    const joins = ts.isBinaryExpression(parent) && parent.operatorToken.kind === ts.SyntaxKind.PlusToken;
    const selects = ts.isConditionalExpression(parent) && parent.condition !== value;
    if (ts.isTemplateSpan(parent)) value = parent.parent;
    else if (joins || selects || ts.isParenthesizedExpression(parent) || ts.isArrayLiteralExpression(parent))
      value = parent;
    else return value;
  }
}

interface BarrierSearch {
  models: ProjectModels;
  program: ProgramAdapter;
  taint: TaintApi;
  /** The kind the engine traces under, for asking whether a part of the value is traced. */
  tracedKind: SinkKind;
  /** The kind a declaration must list to count for the rule. */
  declaredKind: SinkKind;
  /** The request evidence the rule traced with, so that a part reads as traced here as it did there. */
  parameterModel: TaintParameterModel | undefined;
}

function createBarrierSearch({ models, program, taint, tracedKind, declaredKind, parameterModel }: BarrierSearch) {
  const checker = program.getTypeChecker();
  const isTraced = (part: Expression) => !!taint.trace(part, tracedKind, parameterModel);
  const isDeclaredCall = (call: CallExpression) =>
    models.declaredAt(call.expression, 'sanitizers').length > 0 ||
    models.declaredAt(call.expression, 'validators').length > 0;
  // An expression reached twice (one `const` passed at two call sites) keeps its first answer; one
  // still being worked out is a cycle and covers nothing.
  const answers = new Map<Node, Barrier | undefined>();
  const coversKind = (model: DeclaredModel) => model.target.kinds?.includes(declaredKind) === true;

  function validatorGuard(read: Expression): Barrier | undefined {
    if (!models.has('validators')) return;
    const validators = new Map<CallExpression, DeclaredModel>();
    const guard = declaredValidatorGuard(read, read, checker, (call, argumentIndex) => {
      const model = models
        .declaredAt(call.expression, 'validators')
        .find((candidate) => coversKind(candidate) && (candidate.target.argument ?? 0) === argumentIndex);
      if (!model) return;
      validators.set(call, model);
      return model.target.safeWhen ?? true;
    });
    const model = guard && validators.get(guard);
    return guard && model && staysAsChecked(read) ? { model, at: guard } : undefined;
  }

  // The validator saw the value once; a container can be given other contents after that. A primitive
  // binding cannot change in place, and the guard already rules out its reassignment; a primitive field
  // can, through a write to its container or code the container is handed to.
  function staysAsChecked(read: Expression): boolean {
    if (ts.isIdentifier(stripExpression(read)) && isPrimitiveType(checker.getTypeAtLocation(read))) return true;
    const access = staticAccessPath(read);
    return !!access && isOnlyRead(access.root, access.path, { checker, isDeclaredCall });
  }

  // The same for a binding followed back to its initializer or to its callers.
  function holdsWhatItWasGiven(identifier: Identifier): boolean {
    return (
      isPrimitiveType(checker.getTypeAtLocation(identifier)) || isOnlyRead(identifier, [], { checker, isDeclaredCall })
    );
  }

  // A field read is followed only into an object or array the code writes out, where each field is
  // a value this search sees. A field of anything else, a sanitizer's result included, is not what
  // the declaration calls safe.
  function readsWrittenOutContainer(container: Expression): boolean {
    let current = stripExpression(container);
    for (let steps = 0; steps < maxContainerSteps; steps++) {
      if (ts.isObjectLiteralExpression(current) || ts.isArrayLiteralExpression(current)) return true;
      if (ts.isPropertyAccessExpression(current) || ts.isElementAccessExpression(current)) {
        current = stripExpression(current.expression);
        continue;
      }
      const declaration = ts.isIdentifier(current) && checker.getSymbolAtLocation(current)?.valueDeclaration;
      if (!declaration || !ts.isVariableDeclaration(declaration) || !declaration.initializer) return false;
      current = stripExpression(declaration.initializer);
    }
    return false;
  }

  // Every traced part is covered, and at least one part is traced.
  function everyTracedPart(parts: readonly (Expression | undefined)[], hops: number): Barrier | undefined {
    let found: Barrier | undefined;
    for (const part of parts) {
      if (!part || !isTraced(part)) continue;
      const barrier = barrierOf(part, hops);
      if (!barrier) return;
      found ??= barrier;
    }
    return found;
  }

  // A parameter is covered when its taint arrives through call sites and each one passes a covered
  // value. A parameter that is itself request data (a route handler's `req`) has no such call site.
  function callerBarrier(parameter: ParameterDeclaration, identifier: Identifier, hops: number): Barrier | undefined {
    if (hops >= maxCallerHops || parameter.dotDotDotToken || parameter.initializer) return;
    const fn = parameter.parent;
    const source = taint.trace(identifier, tracedKind, parameterModel)?.sourceNode;
    const startsInside =
      !source || (source.getSourceFile() === fn.getSourceFile() && source.pos >= fn.pos && source.end <= fn.end);
    if (startsInside) return;
    const index = fn.parameters.indexOf(parameter);
    const calls = uncappedCallSites(program, fn);
    if (!calls?.length) return;
    // A spread before the parameter's position hides which argument reaches it.
    if (calls.some((call) => call.arguments.slice(0, index + 1).some(ts.isSpreadElement))) return;
    return everyTracedPart(
      calls.map((call) => call.arguments[index]),
      hops + 1,
    );
  }

  function identifierBarrier(identifier: Identifier, hops: number): Barrier | undefined {
    const declaration = checker.getSymbolAtLocation(identifier)?.valueDeclaration;
    if (!declaration || !holdsWhatItWasGiven(identifier)) return;
    if (ts.isParameter(declaration)) return callerBarrier(declaration, identifier, hops);
    if (!ts.isVariableDeclaration(declaration) || !declaration.initializer || !ts.isIdentifier(declaration.name))
      return;
    return isStableVariable(declaration, identifier, program) ? barrierOf(declaration.initializer, hops) : undefined;
  }

  // A project function can return request data it read on its own, so only its declaration as a
  // sanitizer covers its result, and one that shares a name with a built-in conversion is not that
  // conversion.
  function callBarrier(call: CallExpression, hops: number): Barrier | undefined {
    const model = models.declaredAt(call.expression, 'sanitizers').find(coversKind);
    if (model) return { model, at: call };
    const declaration = checker.getResolvedSignature(call)?.declaration;
    if (declaration && isProjectSource(declaration.getSourceFile())) return;
    const parts = passedThrough(call);
    return parts && everyTracedPart(parts, hops);
  }

  function barrierOf(node: Expression, hops: number): Barrier | undefined {
    const expression = stripExpression(node);
    if (answers.has(expression) || answers.size >= maxVisitedExpressions) return answers.get(expression);
    answers.set(expression, undefined);
    const barrier = partBarrier(expression, hops);
    answers.set(expression, barrier);
    return barrier;
  }

  function partBarrier(expression: Expression, hops: number): Barrier | undefined {
    if (ts.isCallExpression(expression)) return callBarrier(expression, hops);
    if (ts.isIdentifier(expression)) return validatorGuard(expression) ?? identifierBarrier(expression, hops);
    if (ts.isPropertyAccessExpression(expression) || ts.isElementAccessExpression(expression)) {
      const container = expression.expression;
      return (
        validatorGuard(expression) ?? (readsWrittenOutContainer(container) ? barrierOf(container, hops) : undefined)
      );
    }
    const operands = operandsOf(expression);
    return operands && everyTracedPart(operands, hops);
  }

  return (expression: Expression) => barrierOf(expression, 0);
}

/**
 * The declared sanitizer or validator that covers every traced part of the value `trace` answers
 * for, with the sink kind it is declared for. Undefined when some part goes around the declarations.
 */
function declaredBarrier(
  trace: Trace | undefined,
  ruleId: string,
  inputs: { models: ProjectModels; program: ProgramAdapter; taint: TaintApi },
): (Barrier & { sinkKind: SinkKind }) | undefined {
  if (!trace || (!inputs.models.has('sanitizers') && !inputs.models.has('validators'))) return;
  const origin = traceOrigins.get(trace);
  const sinkKind = origin && ruleSinkKind(ruleId, origin.sinkKind);
  if (!origin || !sinkKind) return;
  const search = createBarrierSearch({
    ...inputs,
    tracedKind: origin.sinkKind,
    declaredKind: sinkKind,
    parameterModel: origin.parameterModel,
  });
  const barrier = search(composedValue(origin.expression));
  return barrier && { ...barrier, sinkKind };
}

export { declaredBarrier, observeTaint, ruleSinkKinds };
export type { Barrier };
