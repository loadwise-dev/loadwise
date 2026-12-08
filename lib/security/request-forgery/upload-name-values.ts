// upload-client-filename value shapes shared by the multer and the other upload checks: aliases,
// a constant suffix after the client's name, `path.basename(name)`, and callbacks declared apart
// from the call they are passed to.
import { ts } from '../../performance/engine/compiler.js';
import { referencesOf } from '../auth-crypto/shared.js';
import { isReassigned } from '../taint/guards.js';
import { strip } from './shared.js';
import type { CallExpression, Expression, FunctionLikeDeclaration, Identifier, Node } from 'typescript';
import type { CheckerAdapter, SecurityRuleContext } from '../../shared/types.js';

const separator = /[/\\]/;

// The value an identifier holds: a `const`, or a `let` its scope never reassigns.
function aliasInitializer(identifier: Identifier, checker: CheckerAdapter): Expression | undefined {
  const symbol = checker.getSymbolAtLocation(identifier);
  const declaration = symbol?.valueDeclaration;
  if (!symbol || !declaration || !ts.isVariableDeclaration(declaration) || !declaration.initializer) return;
  const list = declaration.parent;
  if (!ts.isVariableDeclarationList(list)) return;
  if (list.flags & ts.NodeFlags.Const) return declaration.initializer;
  if (!(list.flags & ts.NodeFlags.Let) || !ts.isIdentifier(declaration.name)) return;
  const scope = ts.findAncestor(list, (node) => ts.isFunctionLike(node) || ts.isSourceFile(node));
  return scope && !isReassigned(scope, symbol, checker) ? declaration.initializer : undefined;
}

// The client's name inside `${name}`, `${name}.txt` or `name + '.txt'`: a constant suffix without a
// separator leaves two uploads with the same name colliding.
function nameBeforeSuffix(node: Expression): Expression | undefined {
  if (ts.isTemplateExpression(node)) {
    if (node.head.text !== '' || node.templateSpans.length !== 1) return;
    const [span] = node.templateSpans;
    return separator.test(span.literal.text) ? undefined : span.expression;
  }
  if (!ts.isBinaryExpression(node) || node.operatorToken.kind !== ts.SyntaxKind.PlusToken) return;
  const suffix = strip(node.right);
  return ts.isStringLiteralLike(suffix) && !separator.test(suffix.text) ? node.left : undefined;
}

// `path.basename(name)` drops the directories but keeps the name the client chose.
function basenameArgument(call: CallExpression, context: SecurityRuleContext): Expression | undefined {
  const library = context.libraryCall(call);
  if (library?.module !== 'path' || (library.method ?? library.exported) !== 'basename') return;
  const [name] = call.arguments;
  return name && !ts.isSpreadElement(name) ? name : undefined;
}

// The name a callback is declared under: `function onFile() {}` or `const onFile = () => {}`.
function callbackName(callback: Node): Identifier | undefined {
  if (ts.isFunctionDeclaration(callback)) return callback.name;
  let value = callback;
  while (ts.isParenthesizedExpression(value.parent)) value = value.parent;
  const holder = value.parent;
  if (!holder || !ts.isVariableDeclaration(holder) || holder.initializer !== value) return;
  if (!(holder.parent.flags & ts.NodeFlags.Const) || !ts.isIdentifier(holder.name)) return;
  return holder.name;
}

// The places a callback is used: the callback itself when written inline, otherwise every reference
// to the name it is declared under.
function callbackUses(callback: Node, checker: CheckerAdapter): Node[] {
  const name = callbackName(callback);
  if (!name) return [callback];
  return referencesOf(name, callback.getSourceFile(), checker);
}

// The function a callback argument or option value names: written inline, or a function declaration
// or `const` function it refers to.
function namedCallback(value: Node | undefined, checker: CheckerAdapter): FunctionLikeDeclaration | undefined {
  const node = strip(value);
  if (!node) return;
  if (ts.isArrowFunction(node) || ts.isFunctionExpression(node) || ts.isMethodDeclaration(node)) return node;
  const symbol = ts.isShorthandPropertyAssignment(node)
    ? checker.getShorthandAssignmentValueSymbol(node)
    : ts.isIdentifier(node)
      ? checker.getSymbolAtLocation(node)
      : undefined;
  const declaration = symbol?.valueDeclaration;
  if (!declaration) return;
  if (ts.isFunctionDeclaration(declaration)) return declaration;
  if (!ts.isVariableDeclaration(declaration) || !(declaration.parent.flags & ts.NodeFlags.Const)) return;
  const initializer = strip(declaration.initializer);
  return initializer && (ts.isArrowFunction(initializer) || ts.isFunctionExpression(initializer))
    ? initializer
    : undefined;
}

export { aliasInitializer, nameBeforeSuffix, basenameArgument, callbackUses, namedCallback };
