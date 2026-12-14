// Taint through local shapes that hide a plain assignment: elements appended to an array, getters
// and constructor-assigned fields, and values a nested function captured from its creator. Each
// resolves through the engine's own `resolve`, so sanitizers and pruned types apply unchanged.
import { stripExpression as strip } from '../bindings.js';
import { ts } from '../../shared/analysis/compiler.js';
import { declarationOf, partOf } from './trace-nodes.js';
import { returnedExpressions } from './summaries.js';
import { appendsBefore } from './array-writes.js';
import { accessorRead, thisFieldRead } from './accessors.js';
import type { FieldInput } from './accessors.js';
import type {
  CallExpression,
  Expression,
  Identifier,
  NewExpression,
  Node,
  PropertyAccessExpression,
  SignatureDeclaration,
  VariableDeclaration,
} from 'typescript';
import type {
  CheckerAdapter,
  TaintDefaultCall,
  TaintInstance,
  TaintResult,
  TaintState,
  TaintSummaries,
  TraceStep,
} from '../../shared/types.js';
import { hasBitFlag } from '../../shared/analysis/ast-helpers.js';

interface ShapeFlowContext {
  checker: CheckerAdapter;
  summaries: TaintSummaries;
  resolve: (node: Expression | undefined, state: TaintState) => TaintResult | undefined;
  step: (node: Node) => TraceStep;
}

export function createShapeFlows({ checker, summaries, resolve, step }: ShapeFlowContext) {
  // Pins `call` for `fn`'s parameters. When the nearest link for `fn` already pins that call, a new
  // link would decide nothing new, and a constructor that reads its own field (`this.value =
  // this.value`) would grow the chain on every re-entry, so the resolution cache never saw the
  // repeat and the analyzer recursed until the stack ran out. Reusing the chain lets the cache
  // stop the cycle. A farther link for the same call means re-entry through alternating calls
  // (`left.value` reading `right.value` and back), so the chain returns to that link.
  function pin(fn: Node, call: CallExpression | NewExpression, outer: TaintDefaultCall | undefined) {
    let nearest = outer;
    while (nearest && nearest.fn !== fn) nearest = nearest.outer;
    if (nearest?.call === call) return outer;
    for (let link = nearest?.outer; link; link = link.outer) if (link.fn === fn && link.call === call) return link;
    return { fn, call, outer };
  }

  function withStep(result: TaintResult | undefined, node: Node): TaintResult | undefined {
    return result && { ...result, steps: [...result.steps, step(node)] };
  }

  function firstOf(nodes: readonly Expression[], state: TaintState, keepWhole?: boolean): TaintResult | undefined {
    for (const node of nodes) {
      const result = partOf(resolve(node, state), keepWhole);
      if (result) return result;
    }
  }

  // `const parts = []; parts.push(value)`: an element appended before the read.
  function withAppends(
    initial: TaintResult | undefined,
    declaration: VariableDeclaration,
    use: Identifier,
    state: TaintState,
    arrayValue = declaration.initializer,
  ): TaintResult | undefined {
    if (initial) return initial;
    const initializer = strip(arrayValue);
    if (!initializer || !ts.isArrayLiteralExpression(initializer)) return;
    for (const call of appendsBefore(declaration, use, checker, initializer)) {
      const appended = firstOf(call.arguments, state);
      if (appended) return withStep(appended, call);
    }
  }

  // A getter's return, or a field a constructor assigned, of an instance created in view. A getter
  // that traces to nothing leaves the read to the receiver's own fields.
  function resolveAccessor(expression: PropertyAccessExpression, state: TaintState): TaintResult | undefined {
    const thisInputs = thisFieldRead(expression, state.instance, checker);
    if (thisInputs && state.instance)
      return withStep(resolveFieldInputs(thisInputs, state.instance, state), expression);
    const read = accessorRead(expression, checker);
    if (!read) return;
    const inner = { ...state, instance: read.instance };
    const result =
      read.returned !== undefined
        ? firstOf(read.returned, inner, true)
        : read.instance && resolveFieldInputs(read.fieldInputs ?? [], read.instance, inner);
    return withStep(result, expression);
  }

  function resolveFieldInputs(inputs: readonly FieldInput[], instance: TaintInstance, state: TaintState) {
    for (const { expression, inConstructor } of inputs) {
      const inner = inConstructor
        ? {
            ...state,
            instance,
            // The outer pinned call keeps a closure creator's parameter reading its own call.
            defaultCall: pin(inConstructor, instance.creation, state.defaultCall),
          }
        : state;
      const result = partOf(resolve(expression, inner), true);
      if (result) return result;
    }
  }

  // `const read = capture(input); read()`: a nested function returns what it captured from the
  // function that created it. Its own parameters were covered by the return summary. When the call
  // that created it is in view, a creator parameter that reaches the return reads that call's
  // argument, as a return summary would, and other captured values resolve where they live. When
  // the closure is called outside its creator and that call is not in view, such a parameter could
  // only resolve through other calls, which created other closures, so the closure is left untraced.
  function resolveCaptured(call: CallExpression, fn: SignatureDeclaration, state: TaintState) {
    const creator = ts.findAncestor(fn.parent, ts.isFunctionLike);
    if (!creator) return;
    const returned = returnedExpressions(fn) ?? [];
    const creation = creatingCall(call, creator);
    const calledInside =
      creator.getSourceFile() === call.getSourceFile() && creator.pos <= call.pos && call.end <= creator.end;
    for (const index of calledInside ? [] : creator.parameters.keys()) {
      const summary: TaintState = { sinkKind: state.sinkKind, hops: 0, summary: { fn: creator, index } };
      if (!returned.some((node) => resolve(node, summary))) continue;
      if (!creation) return;
      const argument = creation.arguments[index];
      if (!argument || creation.arguments.slice(0, index + 1).some(ts.isSpreadElement)) continue;
      const result = partOf(resolve(argument, state), true);
      if (result) return withStep(withStep(result, creation), call);
    }
    const captured: TaintState = {
      ...state,
      closure: fn,
      ...(creation ? { defaultCall: pin(creator, creation, state.defaultCall) } : {}),
    };
    return withStep(firstOf(returned, captured, true), call);
  }

  // `capture(input)()`, or `const read = capture(input); read()` through const aliases, when that
  // call runs `creator`.
  function creatingCall(call: CallExpression, creator: Node): CallExpression | undefined {
    let callee: Expression | undefined = strip(call.expression);
    const seen = new Set<Node>();
    while (callee && ts.isIdentifier(callee)) {
      const declaration = declarationOf(callee, checker);
      if (
        !declaration ||
        !ts.isVariableDeclaration(declaration) ||
        !hasBitFlag(declaration.parent.flags, ts.NodeFlags.Const)
      )
        return;
      if (seen.has(declaration)) return;
      seen.add(declaration);
      callee = strip(declaration.initializer);
    }
    return callee && ts.isCallExpression(callee) && summaries.localCallee(callee) === creator ? callee : undefined;
  }

  return { withAppends, resolveAccessor, resolveCaptured };
}
