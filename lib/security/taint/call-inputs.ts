import { ts } from '../../shared/analysis/compiler.js';
import { stripExpression as strip } from '../bindings.js';
import { parameterInput } from './binding-inputs.js';
import { stringIsSafe } from './sanitizers.js';
import { returnedExpressions } from './summaries.js';
import { partOf } from './trace-nodes.js';
import type { ResolveNext } from './field-access.js';
import type { Propagation } from '../types/propagation.js';
import type { CallExpression, Expression, SignatureDeclaration } from 'typescript';
import type { CheckerAdapter, TaintResult, TaintState } from '../../shared/types.js';
export function first(
  nodes: readonly Expression[],
  resolveNode: ResolveNext,
  keepWhole?: boolean,
): TaintResult | undefined {
  for (const node of nodes) {
    const result = partOf(resolveNode(node), keepWhole);
    if (result) return result;
  }
}

export function createCallInputs(
  checker: CheckerAdapter,
  maxHops: number,
  resolve: (node: Expression | undefined, state: TaintState) => TaintResult | undefined,
) {
  function returnedArgument(
    call: CallExpression,
    fn: SignatureDeclaration,
    index: number,
    state: TaintState,
  ): TaintResult | undefined {
    const parameter = fn.parameters[index];
    const argument = parameterInput(parameter, call.arguments[index], call, checker);
    if (parameter.dotDotDotToken) {
      const fromRest = first(
        call.arguments.slice(index),
        (node) => resolve(node && ts.isSpreadElement(node) ? node.expression : node, state),
        true,
      );
      if (fromRest) return fromRest;
    }
    if (!argument || ts.isSpreadElement(argument) || parameter.dotDotDotToken) {
      const spread = call.arguments.slice(0, index + 1).find(ts.isSpreadElement);
      const fromSpread = spread && partOf(resolve(spread.expression, state), true);
      if (fromSpread) return fromSpread;
    }
    if (argument && argument === parameter.initializer && state.hops >= maxHops) return;
    return (
      argument &&
      partOf(
        resolve(
          argument,
          argument === parameter.initializer
            ? { ...state, hops: state.hops + 1, defaultCall: { fn, call, outer: state.defaultCall } }
            : state,
        ),
        true,
      )
    );
  }

  // Mappers have a separate receiver rule. For reducers inspect the actual returned
  // element to distinguish projections from counts and constant results.
  function mappedCapture(call: CallExpression, callee: Expression, state: TaintState) {
    if (
      !ts.isPropertyAccessExpression(callee) ||
      !['map', 'flatMap', 'reduce', 'reduceRight'].includes(callee.name.text)
    )
      return;
    const callback = strip(call.arguments[0]);
    if (!callback || !(ts.isArrowFunction(callback) || ts.isFunctionExpression(callback))) return;
    const reducer = callee.name.text === 'reduce' || callee.name.text === 'reduceRight';
    const callbackState = reducer ? state : { ...state, closure: callback };
    return first(returnedExpressions(callback) ?? [], (node) => resolve(node, callbackState));
  }

  function resolvePropagation(
    call: CallExpression,
    callee: Expression,
    { from, name, stringResult, argumentSources }: Propagation,
    state: TaintState,
  ): TaintResult | undefined {
    if (stringIsSafe(state.sinkKind) && (name === 'String' || stringResult)) return;
    if (
      name === 'encodeURIComponent' &&
      (state.sinkKind === 'url' || state.sinkKind === 'redirect' || state.sinkKind === 'header')
    )
      return;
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

  return { mappedCapture, resolvePropagation, returnedArgument };
}
