// Whether a credential route's handler checks a password or one-time code it receives: a password-hash compare,
// a key derivation compared with a stored hash, a constant-time compare of a submitted secret, an OTP check or
// passport's local strategy. Those are what a brute-force attacker guesses against, so auth-route-without-rate-limit
// marks the route confirmed. Token verification (jsonwebtoken, jose) is not: it authenticates an existing session.
import { ts } from '../../shared/analysis/compiler.js';
import { hasBitFlag } from '../../shared/analysis/ast-helpers.js';
import type { CallExpression, Expression, Node } from 'typescript';
import type { CheckerAdapter } from '../../shared/types.js';
import { importedFrom } from '../bindings.js';
import { unwrap } from '../exposure/literals.js';

const passwordCompares = new Set(['compare', 'compareSync']);
const nativeHashVerifiers = new Set(['compare', 'compareSync', 'verify', 'verifySync']);
const verify = new Set(['verify']);

// Package -> the exports or methods that verify a password or one-time code on their own.
const verifierCalls: ReadonlyMap<string, ReadonlySet<string>> = new Map([
  ['bcrypt', passwordCompares],
  ['bcryptjs', passwordCompares],
  ['bcrypt-nodejs', passwordCompares],
  ['bcrypt-ts', passwordCompares],
  ['@node-rs/bcrypt', nativeHashVerifiers],
  ['argon2', verify],
  ['@node-rs/argon2', nativeHashVerifiers],
  ['otplib', new Set(['verify', 'check'])],
  ['speakeasy', verify],
]);

// node:crypto calls that verify only next to a comparison with stored data, since they also hash at signup or check
// webhook signatures.
const keyDerivations = new Set(['scrypt', 'scryptSync', 'pbkdf2', 'pbkdf2Sync']);
const signatureDigests = new Set(['createHmac', 'createHash']);
const storedValue = /hash|stored|digest|derived|saved/i;
const submittedSecret = /password|passphrase|passcode|secret|\bpin\b|otp|\bcode\b|api_?key/i;

// Project functions followed from the handler: `authService.login()` -> `user.checkPassword()` -> bcrypt.
const maxCallDepth = 3;
const maxFollowedFunctions = 40;

type FunctionWithBody = Node & { body: Node };

function rootIdentifier(expression: Expression): Expression {
  let node = unwrap(expression);
  while (ts.isPropertyAccessExpression(node)) node = unwrap(node.expression);
  return node;
}

function calleeName(callee: Expression): string | undefined {
  if (ts.isIdentifier(callee)) return callee.text;
  return ts.isPropertyAccessExpression(callee) ? callee.name.text : undefined;
}

// The { module, name } a call runs: `bcrypt.compare(...)`, or `compare(...)` imported from bcrypt.
function libraryCall(call: CallExpression, checker: CheckerAdapter): { module: string; name: string } | undefined {
  const callee = unwrap(call.expression);
  const name = calleeName(callee);
  const binding = name && importedFrom(rootIdentifier(callee), checker);
  if (!binding) return;
  const methodOrExport = ts.isIdentifier(callee) ? binding.exported : name;
  return methodOrExport ? { module: binding.module, name: methodOrExport } : undefined;
}

function cryptoCallName(node: Node, checker: CheckerAdapter): string | undefined {
  if (!ts.isCallExpression(node)) return;
  const called = libraryCall(node, checker);
  return called?.module === 'crypto' ? called.name : undefined;
}

function enclosingFunction(node: Node): Node {
  return ts.findAncestor(node.parent, ts.isFunctionLike) ?? node.getSourceFile();
}

function contains(root: Node, predicate: (node: Node) => boolean): boolean {
  return predicate(root) || (ts.forEachChild(root, (child) => contains(child, predicate) || undefined) ?? false);
}

// A derived key compared with what was stored: `timingSafeEqual(derived, stored)`, `derived.equals(hash)` or
// `derived === user.passwordHash`.
function comparesWithStored(owner: Node, checker: CheckerAdapter): boolean {
  return contains(owner, (node) => {
    if (cryptoCallName(node, checker) === 'timingSafeEqual') return true;
    if (ts.isCallExpression(node) && ts.isPropertyAccessExpression(node.expression))
      return node.expression.name.text === 'equals';
    if (!ts.isBinaryExpression(node)) return false;
    const kind = node.operatorToken.kind;
    const equality =
      kind === ts.SyntaxKind.EqualsEqualsEqualsToken || kind === ts.SyntaxKind.ExclamationEqualsEqualsToken;
    return equality && [node.left, node.right].some((side) => storedValue.test(side.getText()));
  });
}

// `timingSafeEqual(submittedPassword, storedPassword)`, but not a webhook check against an HMAC or hash digest.
function comparesSubmittedSecret(call: CallExpression, owner: Node, checker: CheckerAdapter): boolean {
  if (contains(owner, (node) => keyDerivations.has(cryptoCallName(node, checker) ?? ''))) return true;
  if (contains(owner, (node) => signatureDigests.has(cryptoCallName(node, checker) ?? ''))) return false;
  return call.arguments.some((argument) => submittedSecret.test(argument.getText()));
}

function cryptoVerifier(call: CallExpression, name: string, checker: CheckerAdapter): boolean {
  const owner = enclosingFunction(call);
  if (keyDerivations.has(name)) return comparesWithStored(owner, checker);
  return name === 'timingSafeEqual' && comparesSubmittedSecret(call, owner, checker);
}

// `bcrypt.compare(...)`, `authenticator.verify(...)` from otplib, or a node:crypto check against stored data.
function verifierText(call: CallExpression, checker: CheckerAdapter): string | undefined {
  const called = libraryCall(call, checker);
  if (!called) return;
  const verifies =
    called.module === 'crypto'
      ? cryptoVerifier(call, called.name, checker)
      : verifierCalls.get(called.module)?.has(called.name);
  return verifies ? `${called.module} ${called.name}` : undefined;
}

// `passport.authenticate('local', ...)` checks a username and password.
function isPassportLocal(call: CallExpression, checker: CheckerAdapter): boolean {
  const callee = unwrap(call.expression);
  if (!ts.isPropertyAccessExpression(callee) || callee.name.text !== 'authenticate') return false;
  if (importedFrom(rootIdentifier(callee), checker)?.module !== 'passport') return false;
  const [strategy] = call.arguments;
  return !!strategy && ts.isStringLiteralLike(strategy) && strategy.text === 'local';
}

function hasBody(node: Node | undefined): node is FunctionWithBody {
  if (!node) return false;
  const isFunction =
    ts.isFunctionDeclaration(node) ||
    ts.isMethodDeclaration(node) ||
    ts.isFunctionExpression(node) ||
    ts.isArrowFunction(node);
  return isFunction && node.body !== undefined;
}

function isProjectFunction(node: Node): boolean {
  const source = node.getSourceFile();
  return !source.isDeclarationFile && !/[\\/]node_modules[\\/]/.test(source.fileName);
}

// What a declaration assigns: `const fn = () => {}`, `{ login: () => {} }` or a JavaScript `this.login = () => {}`.
function assignedValue(declaration: Node | undefined): Node | undefined {
  if (!declaration) return;
  if ((ts.isVariableDeclaration(declaration) || ts.isPropertyAssignment(declaration)) && declaration.initializer)
    return unwrap(declaration.initializer);
  // A JavaScript expando's declaration is the assignment itself, or its left side.
  const assignment = ts.isPropertyAccessExpression(declaration) ? declaration.parent : declaration;
  if (assignment && ts.isBinaryExpression(assignment) && assignment.operatorToken.kind === ts.SyntaxKind.EqualsToken)
    return unwrap(assignment.right);
  return declaration;
}

// The project function a call or handler reference runs, following import aliases and assignments.
function calledFunction(target: Expression, checker: CheckerAdapter): FunctionWithBody | undefined {
  const node = unwrap(target);
  const name = ts.isPropertyAccessExpression(node) ? node.name : node;
  if (!ts.isIdentifier(name)) return;
  let symbol = checker.getSymbolAtLocation(name);
  if (symbol && hasBitFlag(symbol.flags, ts.SymbolFlags.Alias)) symbol = checker.getAliasedSymbol(symbol);
  const declaration = assignedValue(symbol?.valueDeclaration ?? symbol?.declarations?.[0]);
  return hasBody(declaration) && isProjectFunction(declaration) ? declaration : undefined;
}

interface Search {
  checker: CheckerAdapter;
  followed: Set<Node>;
}

function findVerifier(node: Node, search: Search, depth: number): string | undefined {
  if (ts.isCallExpression(node)) {
    const found =
      verifierText(node, search.checker) ??
      (isPassportLocal(node, search.checker) ? 'passport local strategy' : undefined) ??
      followCall(node.expression, search, depth);
    if (found) return found;
  }
  return ts.forEachChild(node, (child) => findVerifier(child, search, depth));
}

function followCall(callee: Expression, search: Search, depth: number): string | undefined {
  if (depth >= maxCallDepth || search.followed.size >= maxFollowedFunctions) return;
  const target = calledFunction(callee, search.checker);
  if (!target || search.followed.has(target)) return;
  search.followed.add(target);
  return findVerifier(target.body, search, depth + 1);
}

// The verifier one of the route's handlers or middleware runs, as "<package> <function>", else undefined.
function credentialVerifier(handlers: readonly Node[], checker: CheckerAdapter): string | undefined {
  const search: Search = { checker, followed: new Set() };
  for (const handler of handlers) {
    // `app.post('/login', login)` or `authController.login`: the function the reference names.
    const isReference = ts.isIdentifier(handler) || ts.isPropertyAccessExpression(handler);
    const referenced = isReference ? calledFunction(handler, checker) : undefined;
    const found = referenced ? findVerifier(referenced.body, search, 1) : findVerifier(handler, search, 0);
    if (found) return found;
  }
  return undefined;
}

export { credentialVerifier };
