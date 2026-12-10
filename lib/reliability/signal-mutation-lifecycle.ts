import { ts } from '../performance/engine/compiler.js';
import { walkSkippingFunctions } from '../performance/frontend/frontend-helpers.js';
import { enclosingFunction } from '../shared/analysis/ast-helpers.js';
import type { Expression, Node } from 'typescript';

export type MutationRule =
  'angular-signal-mutated-in-place' | 'lit-state-mutated-in-place' | 'solid-signal-mutated-in-place';

export interface Mutation {
  site: Node;
  receiver: Expression;
  // Set for a method call such as `push` or `add`, which only mutates when the value is a collection.
  method?: string;
}

export interface ReactiveTarget {
  ruleId: MutationRule;
  // The signal getter call or Lit field the mutation reaches through, possibly below it: `items()[0].tags`.
  base: Expression;
  // The declaration behind the signal or field, which a later write to it is matched against.
  declaration: Node;
  // The declaration of the paired Solid setter.
  setter?: Node;
  // The value the signal or field starts with.
  initial?: Expression;
}

// Methods that run before the next render applies, so a change made there is still rendered.
const beforeRenderMethods: Record<MutationRule, ReadonlySet<string>> = {
  'angular-signal-mutated-in-place': new Set(['constructor', 'ngOnChanges', 'ngOnInit']),
  'lit-state-mutated-in-place': new Set(['constructor', 'willUpdate', 'update']),
  'solid-signal-mutated-in-place': new Set(),
};

function isSuperUpdate(node: Node): boolean {
  if (!ts.isCallExpression(node)) return false;
  const callee = ts.skipOuterExpressions(node.expression);
  return (
    ts.isPropertyAccessExpression(callee) &&
    callee.expression.kind === ts.SyntaxKind.SuperKeyword &&
    callee.name.text === 'update'
  );
}

function superUpdateCanReach(call: Node, site: Node, owner: Node): boolean {
  let exclusiveBranch = false;
  let sharedLoop = false;
  let crossesFinally = false;
  let catchesThrow = false;
  let exits: Node | undefined;
  for (let child = call, parent = call.parent; parent && child !== owner; child = parent, parent = parent.parent) {
    if (ts.isIfStatement(parent) && child === parent.thenStatement && parent.elseStatement) {
      exclusiveBranch ||= site.pos >= parent.elseStatement.pos && site.end <= parent.elseStatement.end;
    }
    if (ts.isIterationStatement(parent, false)) sharedLoop ||= site.pos >= parent.pos && site.end <= parent.end;
    if (ts.isTryStatement(parent)) {
      crossesFinally ||= parent.finallyBlock !== undefined;
      catchesThrow ||= child === parent.tryBlock && parent.catchClause !== undefined;
    }
    if (ts.isBlock(parent) && ts.isExpressionStatement(child) && child.expression === call && parent.end <= site.pos) {
      exits = parent.statements[parent.statements.indexOf(child) + 1];
    }
  }
  const terminates = exits && (ts.isReturnStatement(exits) || (ts.isThrowStatement(exits) && !catchesThrow));
  // Different iterations can take different branches, and a finally block still runs on abrupt completion.
  return (!exclusiveBranch || sharedLoop) && (!terminates || crossesFinally);
}

// Lit renders inside `super.update()`, so a change made after it in `update()` waits for an update nothing requests.
function followsSuperUpdate(owner: Node, mutation: Mutation): boolean {
  let found = false;
  walkSkippingFunctions(owner, (node) => {
    if (!found && node.end <= mutation.site.pos && isSuperUpdate(node))
      found = superUpdateCanReach(node, mutation.site, owner);
  });
  return found;
}

export function isBeforeRender(owner: Node, target: ReactiveTarget, mutation: Mutation): boolean {
  const name = ts.isConstructorDeclaration(owner)
    ? 'constructor'
    : ts.isMethodDeclaration(owner) && owner.name.getText();
  if (name === 'update' && target.ruleId === 'lit-state-mutated-in-place' && followsSuperUpdate(owner, mutation))
    return false;
  if (name && beforeRenderMethods[target.ruleId].has(name)) return true;
  // Solid: code in the function that creates the signal runs once, before the first render reads it.
  return target.setter !== undefined && enclosingFunction(target.declaration) === owner;
}
