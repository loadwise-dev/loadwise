import { ts } from '../performance/engine/compiler.js';
import { symbolOf, unwrapExpression } from '../shared/analysis/ast-semantics.js';
import type { CheckerAdapter } from '../shared/types.js';
import type {
  ArrowFunction,
  FunctionDeclaration,
  FunctionExpression,
  Identifier,
  MethodDeclaration,
  Node,
} from 'typescript';

type ActionFunction = FunctionDeclaration | FunctionExpression | ArrowFunction | MethodDeclaration;
const MAX_VALUE_HOPS = 16;

function actionFunction(node: Node): node is ActionFunction {
  return (
    ts.isFunctionDeclaration(node) ||
    ts.isFunctionExpression(node) ||
    ts.isArrowFunction(node) ||
    ts.isMethodDeclaration(node)
  );
}

// Resolve local and project-file imports through the compiler. Mutable values and declarations
// from dependencies are opaque to the route rule.
function declaredValue(identifier: Identifier, checker: CheckerAdapter): Node | undefined {
  let symbol = symbolOf(identifier, checker);
  if (symbol && symbol.flags & ts.SymbolFlags.Alias) symbol = checker.getAliasedSymbol(symbol);
  const declaration = symbol?.valueDeclaration ?? symbol?.declarations?.[0];
  if (!declaration) return;
  const file = declaration.getSourceFile();
  if (file.isDeclarationFile || /(?:^|[\\/])node_modules[\\/]/.test(file.fileName)) return;
  if (actionFunction(declaration) && declaration.body) return declaration;
  if (ts.isVariableDeclaration(declaration) && declaration.parent.flags & ts.NodeFlags.Const)
    return declaration.initializer;
}

// A local identity wrapper is provably transparent. Leave other wrappers unresolved because
// their returned function may have added a guard.
function transparentArgument(wrapper: Node, checker: CheckerAdapter): number | undefined {
  const handler = resolveRouteValue(wrapper, checker, false);
  if (
    !actionFunction(handler) ||
    !handler.body ||
    (ts.canHaveModifiers(handler) &&
      ts.getModifiers(handler)?.some((modifier) => modifier.kind === ts.SyntaxKind.AsyncKeyword))
  )
    return;
  if ('asteriskToken' in handler && handler.asteriskToken) return;
  if (
    handler.parameters.some(
      (parameter) =>
        !ts.isIdentifier(parameter.name) ||
        parameter.name.text === 'this' ||
        parameter.initializer ||
        parameter.dotDotDotToken,
    )
  )
    return;
  const body = handler.body;
  const statement = ts.isBlock(body) && body.statements.length === 1 ? body.statements[0] : undefined;
  const value = unwrapExpression(
    ts.isBlock(body) ? (statement && ts.isReturnStatement(statement) ? statement.expression : undefined) : body,
  );
  if (!value || !ts.isIdentifier(value)) return;
  const position = handler.parameters.findIndex(
    (parameter) => ts.isIdentifier(parameter.name) && !parameter.dotDotDotToken && parameter.name.text === value.text,
  );
  return position < 0 ? undefined : position;
}

function resolveRouteValue(input: Node, checker: CheckerAdapter, followWrappers = true): Node {
  let value = unwrapExpression(input);
  const seen = new Set<Node>();
  for (; seen.size < MAX_VALUE_HOPS && !seen.has(value);) {
    seen.add(value);
    let next: Node | undefined;
    if (ts.isIdentifier(value)) {
      next = declaredValue(value, checker);
    } else if (followWrappers && ts.isCallExpression(value)) {
      const position = transparentArgument(value.expression, checker);
      if (position !== undefined && !value.arguments.some(ts.isSpreadElement)) next = value.arguments[position];
    }
    if (!next) break;
    value = unwrapExpression(next);
  }
  return value;
}

export { actionFunction, resolveRouteValue };
export type { ActionFunction };
