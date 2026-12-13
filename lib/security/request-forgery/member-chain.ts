// Property chains such as `req.query.next`, used to match a redirect guard to the request property it checks.
import { ts } from '../../shared/analysis/compiler.js';
import { stripExpression as strip } from '../bindings.js';
import type { Expression, Node } from 'typescript';

interface MemberChain {
  root: Expression;
  path: string[];
}

// `req.query.next` or `req.query['next']`: its root and the property names read from it.
function memberChain(node: Expression | undefined): MemberChain | undefined {
  let value = strip(node);
  const names: string[] = [];
  while (value && (ts.isPropertyAccessExpression(value) || ts.isElementAccessExpression(value))) {
    if (ts.isPropertyAccessExpression(value)) names.unshift(value.name.text);
    else if (ts.isStringLiteralLike(value.argumentExpression)) names.unshift(value.argumentExpression.text);
    else return;
    value = strip(value.expression);
  }
  return value && names.length ? { root: value, path: names } : undefined;
}

// `req.query['a.b']` and `req.query.a.b` read different properties, so names are compared one by one.
function samePath(path: readonly string[], expected: readonly string[]) {
  return path.length === expected.length && path.every((name, index) => name === expected[index]);
}

// `Object.assign(req.query, ...)` or `normalize(req)`: a call that receives the root, or an object on
// the way to the target, can overwrite the target without a visible assignment.
function passesChainOwner(scope: Node, chain: MemberChain, isRoot: (node: Expression) => boolean) {
  const ownsTarget = (argument: Expression) => {
    if (isRoot(argument)) return true;
    const owner = memberChain(argument);
    return (
      !!owner &&
      owner.path.length < chain.path.length &&
      samePath(owner.path, chain.path.slice(0, owner.path.length)) &&
      isRoot(owner.root)
    );
  };
  return !!(function visit(node: Node): boolean | undefined {
    if ((ts.isCallExpression(node) || ts.isNewExpression(node)) && node.arguments?.some(ownsTarget)) return true;
    return ts.forEachChild(node, visit);
  })(scope);
}

export { memberChain, samePath, passesChainOwner };
