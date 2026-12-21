import { ts } from '../shared/analysis/compiler.js';
import { REACT_EFFECTS, REACT_MODULES, destructuredImportBinding } from '../performance/frontend/frontend-helpers.js';
import { resolveImportedBinding, staticMemberName, unwrapExpression } from '../shared/analysis/ast-semantics.js';
import { isAccess, isAssignmentOperator } from './source-helpers.js';
import type { CallExpression, Expression, Node } from 'typescript';
import type { CheckerAdapter } from '../shared/types.js';

const maxEffectAliasDepth = 8;

// Shared module binding treats a default export as a value, not a namespace. React's default
// value also exposes its hooks as members.
function defaultReactMemberAlias(callee: Expression, checker: CheckerAdapter): string | undefined {
  let value: Expression | undefined = callee;
  const seen = new Set<Node>();
  while (value && ts.isIdentifier(value) && seen.size < maxEffectAliasDepth) {
    const declaration: Node | undefined = checker.getSymbolAtLocation(value)?.declarations?.[0];
    if (!declaration || seen.has(declaration) || !ts.isVariableDeclaration(declaration)) return;
    if (!ts.isVariableDeclarationList(declaration.parent)) return;
    if ((declaration.parent.flags & ts.NodeFlags.BlockScoped) !== ts.NodeFlags.Const) return;
    seen.add(declaration);
    value = unwrapExpression(declaration.initializer);
    if (!value || !isAccess(value)) continue;
    const binding = resolveImportedBinding(unwrapExpression(value.expression), checker);
    if (binding?.exported === 'default' && REACT_MODULES.includes(binding.module)) return staticMemberName(value);
    return;
  }
}

function reactEffectName(callee: Expression, checker: CheckerAdapter): string | undefined {
  const member = isAccess(callee) ? callee : undefined;
  const binding =
    resolveImportedBinding(member ? unwrapExpression(member.expression) : callee, checker) ??
    (member ? undefined : destructuredImportBinding(callee, checker));
  if (!binding) return defaultReactMemberAlias(callee, checker);
  if (!REACT_MODULES.includes(binding.module)) return;
  if (member && binding.exported !== '*' && binding.exported !== 'default') return;
  return member ? staticMemberName(member) : binding.exported;
}

function reactEffectCall(node: Node, checker: CheckerAdapter): CallExpression | undefined {
  if (!ts.isCallExpression(node)) return;
  const hook = reactEffectName(unwrapExpression(node.expression), checker);
  return hook && REACT_EFFECTS.has(hook) ? node : undefined;
}

// The statement `target = value;` that writes `target`, when it runs as part of `owner` itself.
function assignmentStatementOf(target: Node, owner: Node | undefined): Node | undefined {
  const statement = ts.findAncestor(target, ts.isStatement);
  const assignment = statement && ts.isExpressionStatement(statement) && unwrapExpression(statement.expression);
  if (!statement || !assignment || !ts.isBinaryExpression(assignment)) return;
  if (!isAssignmentOperator(assignment.operatorToken.kind)) return;
  if (ts.findAncestor(target, ts.isFunctionLike) !== owner) return;
  return target.pos >= assignment.left.pos && target.end <= assignment.left.end ? statement : undefined;
}

// A variable initializer is evidence for the callback only while its binding remains unchanged.
function stableEffectCallback(effect: CallExpression, checker: CheckerAdapter): Expression | undefined {
  const callback = unwrapExpression(effect.arguments[0]);
  if (!callback || !ts.isIdentifier(callback)) return callback;
  const symbol = checker.getSymbolAtLocation(callback);
  const declaration = symbol?.declarations?.[0];
  if (!declaration || (!ts.isVariableDeclaration(declaration) && !ts.isFunctionDeclaration(declaration)))
    return callback;
  if (
    ts.isVariableDeclaration(declaration) &&
    ts.isVariableDeclarationList(declaration.parent) &&
    (declaration.parent.flags & ts.NodeFlags.BlockScoped) === ts.NodeFlags.Const
  )
    return callback;
  // A script-global variable declared elsewhere can be reassigned by any file, so its initializer proves nothing.
  if (ts.isVariableDeclaration(declaration) && declaration.getSourceFile() !== effect.getSourceFile()) return;

  const callbackName = callback.text;
  const owner = ts.findAncestor(declaration.parent, ts.isFunctionLike);
  const scope = owner ?? declaration.getSourceFile();
  const statementList = owner ? ('body' in owner ? owner.body : undefined) : scope;
  const registration = effect.parent;
  const initialStatement = ts.isVariableDeclaration(declaration) ? declaration.parent.parent : declaration;
  // Nested execution can reorder writes relative to registration.
  const straightLineRegistration =
    ts.isExpressionStatement(registration) &&
    registration.parent === statementList &&
    initialStatement.parent === statementList &&
    (ts.isFunctionDeclaration(declaration) || initialStatement.end <= registration.pos);

  function laterStatement(statement: Node) {
    return straightLineRegistration && statement.parent === statementList && statement.pos >= registration.end;
  }

  function hasWrite(node: Node): boolean {
    if (ts.isVariableDeclaration(node) && node !== declaration && node.initializer && ts.isIdentifier(node.name)) {
      if (node.name.text === callbackName && checker.getSymbolAtLocation(node.name) === symbol)
        return !ts.isVariableStatement(node.parent.parent) || !laterStatement(node.parent.parent);
    }
    if (ts.isIdentifier(node) && node.text === callbackName && ts.isAssignmentTarget(node)) {
      const parent = node.parent;
      const target =
        ts.isShorthandPropertyAssignment(parent) && parent.name === node
          ? checker.getShorthandAssignmentValueSymbol(parent)
          : checker.getSymbolAtLocation(node);
      if (target === symbol) {
        const statement = assignmentStatementOf(node, owner);
        return !(statement && laterStatement(statement));
      }
    }
    return ts.forEachChild(node, hasWrite) ?? false;
  }

  return hasWrite(scope) ? undefined : callback;
}

export { assignmentStatementOf, reactEffectCall, stableEffectCallback };
