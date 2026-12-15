// Password storage: fast unsalted hashes and bcrypt work factors that are cheap to brute-force.
import { ts } from '../../shared/analysis/compiler.js';
import { isUnshadowedGlobal, memberAccess } from '../../shared/analysis/ast-semantics.js';
import { relativeToBase } from '../../shared/project-root.js';
import {
  fileMentions,
  libraryInfo,
  referencesOf,
  libraryFunction,
  resolveConstant,
  propertyKeyName,
  lastSegment,
  nameWords,
  functionName,
  findProperty,
  hasSpread,
  digestName,
} from './shared.js';
import { isProjectSource, returnedExpressions } from '../taint/summaries.js';
import { bodyOf } from '../declarations.js';
import type { CallExpression, Expression, Node, ParameterDeclaration, SignatureDeclaration } from 'typescript';
import type { CheckerAdapter, LibraryCall, SecurityRuleContext } from '../../shared/types.js';
import { enclosingFunction } from '../../shared/analysis/ast-helpers.js';

const weakAlgorithms = new Set(['md5', 'sha1', 'sha256', 'sha512']);
const passwordWords = new Set(['pass', 'password', 'passwd', 'pwd']);
// Names that mention a password but hold something else, such as a reset token or a verification
// code.
const notPasswordWords = new Set(['token', 'reset', 'code', 'otp', 'salt', 'length', 'field', 'url', 'link', 'email']);
const bcryptHashFunctions = new Set(['hash', 'hashSync']);
const bcryptCostFunctions = new Set(['hash', 'hashSync', 'genSalt', 'genSaltSync']);
const bcryptModules = ['bcrypt', 'bcryptjs', '@node-rs/bcrypt'];
const defaultMinimumBcryptCost = 10;
const bcryptCostRule = 'bcrypt-low-cost';
const bcryptMinimums = new WeakMap<SecurityRuleContext, number | undefined>();
// The HaveIBeenPwned range API takes the first five hex characters of a SHA-1 digest (k-anonymity).
const rangePrefixLength = 5;
const suggestedBcryptCost = 12;
const weakHashMessage =
  'A fast unsalted hash is used for a password; leaked hashes can be cracked at billions of guesses per second. Use `argon2`, `bcrypt` or `crypto.scrypt`.';

function isPasswordName(name: string | undefined) {
  if (!name) return false;
  const words = nameWords(name);
  const mentionsPassword = words.some((word) => passwordWords.has(word)) || /password|passwd/i.test(name);
  return mentionsPassword && !words.some((word) => notPasswordWords.has(word));
}

function containsPasswordName(expression: Expression) {
  let found = false;
  (function visit(node: Node): void {
    if (found || ts.isFunctionLike(node)) return;
    if (ts.isIdentifier(node) && isPasswordName(node.text)) found = true;
    ts.forEachChild(node, visit);
  })(expression);
  return found;
}

// The statement context the finished digest lands in: its variable, property, assignment target or
// function.
function digestLandsInPasswordName(top: Node): boolean {
  let current = top;
  while (
    current.parent &&
    (ts.isParenthesizedExpression(current.parent) ||
      ts.isAsExpression(current.parent) ||
      ts.isAwaitExpression(current.parent))
  )
    current = current.parent;
  const parent = current.parent;
  if (!parent) return false;
  if (ts.isVariableDeclaration(parent) && ts.isIdentifier(parent.name)) return isPasswordName(parent.name.text);
  if (ts.isPropertyAssignment(parent) || ts.isPropertyDeclaration(parent))
    return isPasswordName(propertyKeyName(parent.name));
  if (ts.isBinaryExpression(parent) && parent.operatorToken.kind === ts.SyntaxKind.EqualsToken)
    return isPasswordName(lastSegment(parent.left));
  if (ts.isReturnStatement(parent)) {
    const fn = enclosingFunction(parent);
    return !!fn && isPasswordName(functionName(fn));
  }
  return false;
}

// A digest passed straight into bcrypt is a pre-hash, not the stored value.
function isBcryptInput(top: Node, context: SecurityRuleContext) {
  const parent = top.parent;
  if (!parent || !ts.isCallExpression(parent) || !parent.arguments.some((argument) => argument === top)) return false;
  return bcryptHashFunctions.has(libraryFunction(parent, context, bcryptModules) ?? '');
}

// `createHash('sha1').update(a).update(b).digest('hex')`: the outermost call of the chain and every
// update argument.
function hashChain(hashCall: CallExpression): { top: Node; updates: Expression[] } {
  const updates: Expression[] = [];
  let top: Node = hashCall;
  for (;;) {
    const access = top.parent;
    const call = access?.parent;
    if (!ts.isPropertyAccessExpression(access) || access.expression !== top || !call || !ts.isCallExpression(call))
      break;
    if (call.expression !== access) break;
    if (access.name.text === 'update' && call.arguments[0]) updates.push(call.arguments[0]);
    top = call;
  }
  return { top, updates };
}

// A digest stored in a const and handed to `timingSafeEqual` is normalising a credential for
// comparison.
function isComparedInConstantTime(top: Node, context: SecurityRuleContext) {
  const declaration = top.parent;
  if (!declaration || !ts.isVariableDeclaration(declaration) || !ts.isIdentifier(declaration.name)) return false;
  const scope = enclosingFunction(declaration) ?? context.sourceFile;
  return referencesOf(declaration.name, scope, context.checker).some((reference) => {
    const call = reference.parent;
    return (
      ts.isCallExpression(call) &&
      call.arguments.includes(reference) &&
      call.expression.getText().endsWith('timingSafeEqual')
    );
  });
}

function isRangePrefixCall(call: CallExpression): boolean {
  if (!ts.isPropertyAccessExpression(call.expression)) return false;
  const method = call.expression.name.text;
  if (method !== 'slice' && method !== 'substring') return false;
  const [start, end] = call.arguments;
  return (
    start !== undefined &&
    end !== undefined &&
    ts.isNumericLiteral(ts.skipOuterExpressions(start)) &&
    ts.isNumericLiteral(ts.skipOuterExpressions(end)) &&
    start.getText() === '0' &&
    end.getText() === String(rangePrefixLength)
  );
}

// `createHash('sha1')...digest('hex').slice(0, 5)` or `const sha1 = ...; sha1.slice(0, 5)` for the
// HIBP k-anonymity range lookup is never stored.
function isBreachRangePrefix(top: Node, context: SecurityRuleContext) {
  if (ts.isCallExpression(top) && isRangePrefixCall(top)) return true;
  let current = top;
  while (
    current.parent &&
    (ts.isParenthesizedExpression(current.parent) ||
      ts.isAsExpression(current.parent) ||
      ts.isAwaitExpression(current.parent))
  ) {
    current = current.parent;
  }
  const declaration = current.parent;
  if (!declaration || !ts.isVariableDeclaration(declaration) || !ts.isIdentifier(declaration.name)) return false;
  const scope = enclosingFunction(declaration) ?? context.sourceFile;
  if (
    ts.canHaveModifiers(declaration.parent.parent) &&
    ts.getModifiers(declaration.parent.parent)?.some((modifier) => modifier.kind === ts.SyntaxKind.ExportKeyword)
  )
    return false;
  const uses = referencesOf(declaration.name, scope, context.checker);
  let hasPrefix = false;
  for (const reference of uses) {
    if (ts.findAncestor(reference, ts.isTypeQueryNode)) continue;
    const access = reference.parent;
    if (!ts.isPropertyAccessExpression(access) || access.expression !== reference) return false;
    const call = access.parent;
    if (!ts.isCallExpression(call) || call.expression !== access) return false;
    if (isRangePrefixCall(call)) {
      hasPrefix = true;
      continue;
    }
    // The range API returns suffixes for local comparison with the remainder of the digest.
    if (
      !['slice', 'substring'].includes(access.name.text) ||
      call.arguments.length !== 1 ||
      call.arguments[0].getText() !== String(rangePrefixLength)
    )
      return false;
  }
  return hasPrefix;
}

// The parts joined by `a + ':' + b` or `${a}:${b}`, with each literal piece kept as text.
function joinedParts(expression: Expression): (string | Expression)[] {
  const value = ts.skipOuterExpressions(expression);
  if (ts.isBinaryExpression(value) && value.operatorToken.kind === ts.SyntaxKind.PlusToken)
    return [...joinedParts(value.left), ...joinedParts(value.right)];
  if (ts.isStringLiteralLike(value)) return [value.text];
  if (!ts.isTemplateExpression(value)) return [value];
  return [value.head.text, ...value.templateSpans.flatMap((span) => [span.expression, span.literal.text])];
}

// HTTP Digest authentication's HA1 is MD5 of `username:realm:password`, fixed by RFC 7616. The realm
// and password operands are required by name, so a salted `salt:username:password` hash still counts.
function isDigestAuthHa1(inputs: readonly Expression[]) {
  const parts = inputs
    .flatMap(joinedParts)
    .flatMap<string | Expression>((part) => (typeof part === 'string' ? part.split(/(:)/).filter(Boolean) : [part]));
  const separators = parts.filter((part) => part === ':').length;
  if (parts.length !== 5 || separators !== 2) return false;
  if (!parts.every((part, index) => (index % 2 === 1) === (part === ':'))) return false;
  const [, , realm, , password] = parts;
  const realmNamed = /realm/i.test(typeof realm === 'string' ? realm : (lastSegment(realm) ?? ''));
  return realmNamed && typeof password !== 'string' && containsPasswordName(password);
}

function isKeyDerivationOrDigestAuth(top: Node, inputs: readonly Expression[], context: SecurityRuleContext) {
  const fn = enclosingFunction(top);
  const fnText = fn ? fn.getText() : '';
  const fnName = fn && 'name' in fn && fn.name && ts.isIdentifier(fn.name) ? fn.name.text : '';
  if (/\b(?:createCipheriv|createDecipheriv|EVP_BytesToKey)\b/i.test(fnText)) return true;
  if (
    /^(?:getKeyAndIv|deriveKey|evpBytesToKey)$/i.test(fnName) &&
    /\b(?:createCipheriv|createDecipheriv|EVP_BytesToKey)\b/i.test(context.sourceFile.text)
  )
    return true;
  return isDigestAuthHa1(inputs);
}

function isTokenDerivationFunction(node: Node): boolean {
  const fn = enclosingFunction(node);
  const name = fn ? functionName(fn) : undefined;
  return Boolean(name && /token$/i.test(name));
}

function reportWeakHash(node: Node, top: Node, inputs: readonly Expression[], context: SecurityRuleContext) {
  if (isBcryptInput(top, context) || isComparedInConstantTime(top, context)) return;
  if (isBreachRangePrefix(top, context) || isKeyDerivationOrDigestAuth(top, inputs, context)) return;
  if (isTokenDerivationFunction(top)) return;
  if (inputs.some(containsPasswordName) || digestLandsInPasswordName(top))
    context.report(node, 'weak-password-hash', weakHashMessage);
}

// The weak algorithm a non-crypto hashing package call computes: `md5(x)`, `CryptoJS.SHA1(x)`,
// `sha256(x)` from crypto-js.
function packageHashAlgorithm(info: LibraryCall): string | undefined {
  if (info.module === 'md5') return info.method ? undefined : 'md5';
  if (!info.module) return;
  const subpath = /^crypto-js\/(md5|sha1|sha256|sha512)$/i.exec(info.module);
  if (subpath) return info.method ? undefined : subpath[1].toLowerCase();
  if (info.module !== 'crypto-js') return;
  const name = (info.method ?? info.exported ?? '').toLowerCase();
  return weakAlgorithms.has(name) ? name : undefined;
}

// A weak digest computed by `call`: `{ top, inputs }` for the finished chain and the hashed values.
interface WeakDigest {
  top: Node;
  inputs: readonly Expression[];
}

function weakDigest(call: CallExpression, context: SecurityRuleContext): WeakDigest | undefined {
  const callee = call.expression;
  if (
    ts.isPropertyAccessExpression(callee) &&
    callee.name.text === 'digest' &&
    ts.isPropertyAccessExpression(callee.expression) &&
    callee.expression.name.text === 'subtle' &&
    isUnshadowedGlobal(callee.expression.expression, 'crypto', context.checker)
  ) {
    const [algorithm, input] = call.arguments;
    if (input && ts.isStringLiteralLike(algorithm) && weakAlgorithms.has(digestName(algorithm.text)))
      return { top: call, inputs: [input] };
  }
  const info = libraryInfo(call, context);
  if (!info?.module) return;
  if (info.module !== 'crypto')
    return packageHashAlgorithm(info) && call.arguments.length ? { top: call, inputs: [call.arguments[0]] } : undefined;
  if ((info.method ?? info.exported) !== 'createHash') return;
  const algorithm = call.arguments[0] && resolveConstant(call.arguments[0], context.checker);
  if (!algorithm || !ts.isStringLiteralLike(algorithm) || !weakAlgorithms.has(digestName(algorithm.text))) return;
  const { top, updates } = hashChain(call);
  return { top, inputs: updates };
}

// The innermost call of a chain such as `createHash('md5').update(data).digest('hex')`.
function chainStart(expression: Expression) {
  let call = ts.skipOuterExpressions(expression);
  while (ts.isCallExpression(call) && ts.isPropertyAccessExpression(call.expression)) {
    const receiver = ts.skipOuterExpressions(call.expression.expression);
    if (!ts.isCallExpression(receiver)) break;
    call = receiver;
  }
  return call;
}

// `const hash = (data) => createHash('md5').update(data).digest('hex')`: the parameter indexes a
// project helper returns a weak digest of. A helper whose own input is password-named is reported
// inside it instead.
function weakDigestParameters(fn: SignatureDeclaration, context: SecurityRuleContext) {
  const indexes = new Set<number>();
  for (const expression of returnedExpressions(fn) ?? []) {
    const start = chainStart(expression);
    const digest = ts.isCallExpression(start) ? weakDigest(start, context) : undefined;
    if (!digest || digest.top !== ts.skipOuterExpressions(expression) || digest.inputs.some(containsPasswordName))
      continue;
    for (const input of digest.inputs) {
      const value = ts.skipOuterExpressions(input);
      const index = fn.parameters.findIndex(
        (parameter: ParameterDeclaration) =>
          ts.isIdentifier(parameter.name) && ts.isIdentifier(value) && parameter.name.text === value.text,
      );
      if (index >= 0) indexes.add(index);
    }
  }
  return [...indexes];
}

// One call deep: `security.hash(req.body.password)` where the project helper computes a fast
// unsalted digest.
function checkLocalWeakHash(call: CallExpression, context: SecurityRuleContext) {
  if (!call.arguments.some(containsPasswordName) && !digestLandsInPasswordName(call)) return;
  const fn = context.checker.getResolvedSignature(call)?.declaration;
  if (!fn || !ts.isFunctionLike(fn) || !bodyOf(fn) || !isProjectSource(fn.getSourceFile())) return;
  if (!fileMentions(fn.getSourceFile(), ['crypto', 'md5'])) return;
  const inputs = weakDigestParameters(fn, context)
    .map((index) => call.arguments[index])
    .filter(Boolean);
  if (!inputs.length) return;
  if (
    isBcryptInput(call, context) ||
    isComparedInConstantTime(call, context) ||
    isBreachRangePrefix(call, context) ||
    isKeyDerivationOrDigestAuth(call, inputs, context) ||
    isTokenDerivationFunction(call)
  )
    return;
  if (inputs.some(containsPasswordName) || digestLandsInPasswordName(call))
    context.report(call, 'weak-password-hash', weakHashMessage);
}

function checkWeakPasswordHash(call: CallExpression, context: SecurityRuleContext) {
  const digest =
    (ts.isPropertyAccessExpression(call.expression) && call.expression.name.text === 'digest') ||
    fileMentions(context.sourceFile, ['crypto', 'md5'])
      ? weakDigest(call, context)
      : undefined;
  if (digest) return reportWeakHash(call, digest.top, digest.inputs, context);
  checkLocalWeakHash(call, context);
}

// A numeric literal or a const that resolves to one; a conditional on the test environment yields
// its other branch.
function literalCost(expression: Expression, checker: CheckerAdapter, seen = new Set<Node>()): number | undefined {
  if (seen.has(expression) || seen.size > 16) return;
  seen.add(expression);
  const node = resolveConstant(expression, checker);
  if (ts.isNumericLiteral(node)) return Number(node.text);
  if (!ts.isConditionalExpression(node)) return;
  const comparison = testEnvironmentComparison(node.condition, checker);
  if (comparison === 'equal') return literalCost(node.whenFalse, checker, seen);
  if (comparison === 'notEqual') return literalCost(node.whenTrue, checker, seen);
}

// Whether a condition is exactly `process.env.NODE_ENV === 'test'` or its negation (or their loose
// forms). A compound condition such as `env === 'test' || flag` does not settle which branch
// production takes.
function testEnvironmentComparison(condition: Expression, checker: CheckerAdapter): 'equal' | 'notEqual' | undefined {
  const node = ts.skipOuterExpressions(condition);
  if (!ts.isBinaryExpression(node)) return;
  const isTestLiteral = (side: Expression) => {
    const value = ts.skipOuterExpressions(side);
    return ts.isStringLiteralLike(value) && value.text === 'test';
  };
  const subject = isTestLiteral(node.left) ? node.right : isTestLiteral(node.right) ? node.left : undefined;
  const variable = subject && memberAccess(ts.skipOuterExpressions(subject));
  if (variable?.name !== 'NODE_ENV') return;
  const env = memberAccess(ts.skipOuterExpressions(variable.receiver));
  if (env?.name !== 'env' || !isUnshadowedGlobal(ts.skipOuterExpressions(env.receiver), 'process', checker)) return;
  const operator = node.operatorToken.kind;
  if (operator === ts.SyntaxKind.EqualsEqualsEqualsToken || operator === ts.SyntaxKind.EqualsEqualsToken)
    return 'equal';
  if (operator === ts.SyntaxKind.ExclamationEqualsEqualsToken || operator === ts.SyntaxKind.ExclamationEqualsToken)
    return 'notEqual';
}

function underTestEnvironmentBranch(node: Node, checker: CheckerAdapter) {
  for (let child: Node = node, parent: Node | undefined = node.parent; parent; child = parent, parent = parent.parent) {
    if (ts.isFunctionLike(parent)) return false;
    if (!ts.isConditionalExpression(parent) && !ts.isIfStatement(parent)) continue;
    const condition = ts.isIfStatement(parent) ? parent.expression : parent.condition;
    const taken = ts.isIfStatement(parent) ? parent.thenStatement : parent.whenTrue;
    const alternate = ts.isIfStatement(parent) ? parent.elseStatement : parent.whenFalse;
    const comparison = testEnvironmentComparison(condition, checker);
    if ((child === taken && comparison === 'equal') || (child === alternate && comparison === 'notEqual')) return true;
  }
  return false;
}

function configuredBcryptMinimum(context: SecurityRuleContext): number | undefined {
  if (!bcryptMinimums.has(context)) {
    const directory = context.policy?.projectDirectory;
    const minimum = context.policy?.ruleOptions?.(
      bcryptCostRule,
      directory && relativeToBase(directory, context.sourceFile.fileName),
    )?.minCost;
    bcryptMinimums.set(context, typeof minimum === 'number' ? minimum : undefined);
  }
  return bcryptMinimums.get(context);
}

// The cost a bcrypt call receives: the positional number, or `{ cost }` in @node-rs/bcrypt 2.
function costArgument(argument: Expression | undefined, checker: CheckerAdapter): Expression | undefined {
  const options = argument && resolveConstant(argument, checker);
  if (!options || !ts.isObjectLiteralExpression(options)) return argument;
  const property = hasSpread(options) ? undefined : findProperty(options, 'cost');
  if (!property) return;
  return ts.isPropertyAssignment(property) ? property.initializer : property.name;
}

function checkBcryptCost(call: CallExpression, context: SecurityRuleContext) {
  if (!fileMentions(context.sourceFile, bcryptModules)) return;
  const name = libraryFunction(call, context, bcryptModules);
  if (!name || !bcryptCostFunctions.has(name)) return;
  const costIndex = name === 'hash' || name === 'hashSync' ? 1 : 0;
  const argument = costArgument(call.arguments[costIndex], context.checker);
  if (!argument) return;
  const cost = literalCost(argument, context.checker);
  if (cost === undefined || underTestEnvironmentBranch(call, context.checker)) return;
  const configuredMinimum = configuredBcryptMinimum(context);
  const minimumBcryptCost = configuredMinimum ?? defaultMinimumBcryptCost;
  if (cost >= minimumBcryptCost) return;
  const guidance = minimumBcryptCost <= suggestedBcryptCost ? ' (' + suggestedBcryptCost + ' is a common choice)' : '';
  context.report(
    argument,
    bcryptCostRule,
    `bcrypt cost ${cost} is below the minimum of ${minimumBcryptCost} and is cheap to brute-force. Use ${minimumBcryptCost} or higher${guidance} and measure the hashing time on your hardware.`,
    undefined,
    configuredMinimum === undefined ? undefined : { bcryptMinimumCost: configuredMinimum },
  );
}

export { checkWeakPasswordHash, checkBcryptCost, containsPasswordName, literalCost, underTestEnvironmentBranch };
