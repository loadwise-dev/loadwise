import { ts } from '../shared/analysis/compiler.js';
import { unwrapExpression } from '../shared/analysis/ast-semantics.js';
import { forgetOverwritten, mutatedSymbolOf, recordAlias, stateSymbolOfRoot } from './react-state-aliases.js';
import type { Aliases, WritersByName } from './react-state-aliases.js';
import { mayBeReboundBeforeRunning, stateSetterCalledBy } from './react-state-setter.js';
import { walkRunningCode } from './react-state-walker.js';
import { findingAt } from './source-helpers.js';
import { walkNodes } from './walk.js';
import type { Expression, Identifier, Node, SourceFile } from 'typescript';
import type { CheckerAdapter, Finding } from '../shared/types.js';

// Array methods that change the array in place and return it, so `setTags(tags.sort())` hands the setter its own value.
const receiverReturningMethods = new Set(['sort', 'reverse', 'fill', 'copyWithin']);

// The state name a setter argument hands back: `items` itself, or the receiver of `items.sort()`.
function handedBackName(argument: Expression): Identifier | undefined {
  if (ts.isIdentifier(argument)) return argument;
  if (!ts.isCallExpression(argument)) return;
  const callee = unwrapExpression(argument.expression);
  if (!ts.isPropertyAccessExpression(callee) || !receiverReturningMethods.has(callee.name.text)) return;
  const receiver = unwrapExpression(callee.expression);
  return ts.isIdentifier(receiver) ? receiver : undefined;
}

function checkStateMutations(sourceFile: SourceFile, file: string, checker: CheckerAdapter, findings: Finding[]) {
  // A call sits inside every function that encloses it, so each is reported once.
  const reported = new Set<Node>();
  const writersByName: WritersByName = new Map();
  walkNodes(sourceFile, (node: Node) => {
    if (!ts.isFunctionLike(node) || !('body' in node) || !node.body) return;
    const aliases: Aliases = { referents: new Map(), changes: undefined };
    // What each call's first argument referred to when read, before later arguments could rebind the name.
    const passed = new Map<Node, object | undefined>();
    // Source order puts the mutation before the setter call it feeds; a mutation after the call is another update.
    const changedCalls = walkRunningCode(
      node.body,
      { checker, aliases, writersByName },
      (inner: Node) => {
        forgetOverwritten(inner, checker, aliases);
        recordAlias(inner, checker, aliases, writersByName);
        if (!ts.isCallExpression(inner)) return;
        const setter = stateSetterCalledBy(inner, checker);
        const argument = inner.arguments[0] && unwrapExpression(inner.arguments[0]);
        const name = argument && handedBackName(argument);
        if (!setter?.stateSymbol || !name) return;
        if (checker.getSymbolAtLocation(name) !== setter.stateSymbol) return;
        // `tags.sort()` counts only when it is the built-in in-place sort of that state.
        if (name !== argument && mutatedSymbolOf(argument, checker, aliases) !== setter.stateSymbol) return;
        // A reassigned state binding hands the setter another value, not the mutated one.
        return passed.get(inner) === setter.stateSymbol ? setter.stateSymbol : undefined;
      },
      (operation) => {
        const first = ts.isCallExpression(operation) ? operation.arguments[0] : undefined;
        const name = first && handedBackName(unwrapExpression(first));
        if (first) passed.set(operation, stateSymbolOfRoot(name ?? first, checker, aliases));
        return mutatedSymbolOf(operation, checker, aliases);
      },
    );
    for (const call of changedCalls) {
      const argument = handedBackName(unwrapExpression(call.arguments[0]));
      if (reported.has(call) || !argument) continue;
      if (mayBeReboundBeforeRunning(call, argument, checker)) continue;
      reported.add(call);
      findings.push(
        findingAt(
          sourceFile,
          file,
          call,
          'react-state-mutated-in-place',
          'This state value is changed in place and then passed back to its own setter. React compares by reference, sees the same object and skips the re-render. Set a copy instead, such as `setItems([...items, item])`.',
        ),
      );
    }
  });
}

export { checkStateMutations };
