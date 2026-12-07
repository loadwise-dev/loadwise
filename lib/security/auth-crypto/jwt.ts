// jsonwebtoken, @nestjs/jwt, jwt-decode, jose, fast-jwt and passport-jwt misuse: unverified payloads,
// unpinned algorithms, `none`, no expiry.
import { calleeName } from '../../performance/analysis/call-syntax.js';
import { ts } from '../../performance/engine/compiler.js';
import { isEffectivelySet, unwrapExpression } from '../../shared/analysis/ast-semantics.js';
import { signingAlgorithm, signingSourceHash } from './signing-algorithm.js';
import { isClientSideFile, isVerifiedForClaim, isVerifiedInside, isWithin } from './jwt-decode-helpers.js';
import {
  fastJwt,
  fastJwtFactoryCall,
  isFastJwtFactory,
  isUnsecuredJwtDecode,
  jose,
  joseBuilderCall,
  passportJwtOptions,
} from './jwt-libraries.js';
import { importedFrom } from '../bindings.js';
import {
  fileMentions,
  libraryInfo,
  libraryFunction,
  resolveConstant,
  propertyKeyName,
  findProperty,
  hasSpread,
  functionName,
  isFunctionExpressionLike,
  referencesOf,
} from './shared.js';
import type {
  CallExpression,
  Expression,
  Identifier,
  NewExpression,
  Node,
  ObjectLiteralExpression,
  ParameterDeclaration,
  PropertyAccessExpression,
  PropertyAssignment,
  SignatureDeclaration,
} from 'typescript';
import type { CheckerAdapter, ProgramAdapter, SecurityRuleContext, SymbolAdapter } from '../../shared/types.js';
import { enclosingFunction } from '../../shared/analysis/ast-helpers.js';

const nestJwt = '@nestjs/jwt';
const signLibraries = ['jsonwebtoken', nestJwt];
const jwtLibraries = [...signLibraries, 'jwt-decode', jose, fastJwt];
const signNames = new Set(['sign', 'signAsync']);
const nestVerifyNames = new Set(['verify', 'verifyAsync']);
// `expiresAt` is a custom claim the project's own verification reads, as in `{ id, expiresAt:
// addHours(now, 24) }`.
const expiryClaims = ['exp', 'expiresAt'];
// jose and fast-jwt verification enforces only the standard claim.
const standardExpiryClaims = ['exp'];
// What the JwtModule registration of a provider's module proves; each field is undefined when unknown.
interface ModuleJwtOptions {
  // `signOptions.expiresIn` is set.
  expiry?: boolean;
  // `verifyOptions.algorithms` is set.
  verifyAlgorithms?: boolean;
  // A `publicKey` is configured.
  publicKey?: boolean;
}
const moduleOptionsCache = new WeakMap<ProgramAdapter, Map<SymbolAdapter, ModuleJwtOptions>>();
const authFunctionName = /auth|guard|authenticate|authorize/i;
const authMethodNames = new Set(['canActivate', 'validate']);
const requestUserTarget = /^(?:req|request|ctx\.state|context\.state)\.user$/;
const databaseMethodNames = new Set([
  'find',
  'findOne',
  'findFirst',
  'findUnique',
  'findMany',
  'findOneBy',
  'findBy',
  'findById',
  'findByPk',
  'findOneOrFail',
  'where',
  'andWhere',
  'update',
  'updateMany',
  'delete',
  'deleteMany',
  'count',
  'exists',
]);
// Claims that are read for housekeeping, not for an access decision.
const harmlessClaims = new Set(['exp', 'iat', 'nbf', 'header']);
const noneAlgorithm = 'none';
const asymmetricKeyName = /public|pem|cert|jwk/i;
const messages = {
  decode:
    '`decode` does not check the signature, so anyone can forge this payload. Use `verify` with the expected algorithms before trusting any claim.',
  verify:
    "This `jwt.verify` call does not pin `algorithms`, so the token header chooses how it is checked. Pass the algorithms you sign with, for example `{ algorithms: ['RS256'] }`.",
  nestVerify:
    "This `JwtService` verify call does not pin `algorithms`, and its JwtModule registration sets no `verifyOptions.algorithms`, so the token header chooses how it is checked. Pass the algorithms you sign with, for example `{ algorithms: ['RS256'] }`.",
  strategyVerify:
    "This passport-jwt strategy does not pin `algorithms`, so the token header chooses how it is checked. Add the algorithms you sign with, for example `algorithms: ['RS256']`.",
  none: 'The `none` algorithm accepts unsigned tokens. Remove it and list only the algorithms you sign with.',
  unsecured:
    '`UnsecuredJWT` reads and writes tokens with the `none` algorithm, which carry no signature. Use `SignJWT` and `jwtVerify` with a key.',
  expiry:
    'This token is signed without an expiry, so a leaked token works forever. Set `expiresIn` (or an `exp` claim) and rotate with refresh tokens.',
  joseExpiry:
    'This token is signed without an expiry, so a leaked token works forever. Add `.setExpirationTime(...)` to the `SignJWT` chain (or an `exp` claim) and rotate with refresh tokens.',
};
const sharedSecretReason = 'The key is a shared secret, so an unpinned algorithm is less exploitable here.';
const opaquePayloadReason = 'The token payload is not an object literal, so an `exp` claim may be set elsewhere.';

function isDecodeCall(call: CallExpression, context: SecurityRuleContext) {
  if (fastJwtFactoryCall(call.expression, 'createDecoder', context)) return true;
  const info = libraryInfo(call, context);
  if (!info?.module) return false;
  if (info.module === 'jwt-decode') return !info.method;
  if (info.module === jose) return info.exported === 'decodeJwt' && !info.method;
  if (info.module !== 'jsonwebtoken' && info.module !== '@nestjs/jwt') return false;
  return (info.method ?? info.exported) === 'decode';
}

function isExpressMiddlewareShape(fn: SignatureDeclaration) {
  const names = fn.parameters.map((parameter: ParameterDeclaration) => parameter.name.getText());
  return names.length === 3 && /^(?:req|request)$/.test(names[0]) && names[1].startsWith('res') && names[2] === 'next';
}

function isAuthFunction(fn: SignatureDeclaration) {
  const name = functionName(fn);
  if (name && (authMethodNames.has(name) || authFunctionName.test(name))) return true;
  return isExpressMiddlewareShape(fn);
}

function insideAuthFunction(node: Node) {
  for (let fn = enclosingFunction(node); fn; fn = enclosingFunction(fn)) if (isAuthFunction(fn)) return true;
  return false;
}

// Where the decoded value goes: a variable it is bound to, a property it is assigned to, or a claim
// read at once.
interface ValueSite {
  variable?: Identifier;
  assignedTo?: string;
  claim?: PropertyAccessExpression;
}

function valueSite(call: CallExpression): ValueSite {
  let current: Node = call;
  while (
    current.parent &&
    (ts.isParenthesizedExpression(current.parent) ||
      ts.isAsExpression(current.parent) ||
      ts.isNonNullExpression(current.parent) ||
      ts.isAwaitExpression(current.parent))
  )
    current = current.parent;
  const parent = current.parent;
  if (parent && ts.isVariableDeclaration(parent) && parent.initializer === current)
    return ts.isIdentifier(parent.name) ? { variable: parent.name } : {};
  if (
    parent &&
    ts.isBinaryExpression(parent) &&
    parent.right === current &&
    parent.operatorToken.kind === ts.SyntaxKind.EqualsToken
  )
    return { assignedTo: parent.left.getText().replaceAll(/\s+/g, '') };
  if (parent && ts.isPropertyAccessExpression(parent) && parent.expression === current) return { claim: parent };
  return {};
}

function isInsideFunctionBetween(node: Node, boundary: Node) {
  for (let current: Node | undefined = node.parent; current && current !== boundary; current = current.parent)
    if (ts.isFunctionLike(current)) return true;
  return false;
}

function isDatabaseFilterUse(reference: Node) {
  const call = ts.findAncestor(
    reference,
    (node: Node): node is CallExpression =>
      ts.isCallExpression(node) && databaseMethodNames.has(calleeName(node) ?? ''),
  );
  if (!call || !call.arguments.some((argument: Expression) => isWithin(reference, argument))) return false;
  return !isInsideFunctionBetween(reference, call);
}

function isAssignedToRequestUser(reference: Node) {
  const assignment = ts.findAncestor(reference, ts.isBinaryExpression);
  return (
    assignment?.operatorToken.kind === ts.SyntaxKind.EqualsToken &&
    requestUserTarget.test(assignment.left.getText().replaceAll(/\s+/g, '')) &&
    isWithin(reference, assignment.right)
  );
}

// `if (decoded && decoded.exp)`: the value is tested, not trusted.
function isTruthinessCheck(reference: Node) {
  const parent = reference.parent;
  if (ts.isPrefixUnaryExpression(parent)) return parent.operator === ts.SyntaxKind.ExclamationToken;
  if (ts.isIfStatement(parent)) return parent.expression === reference;
  if (ts.isConditionalExpression(parent)) return parent.condition === reference;
  return (
    ts.isBinaryExpression(parent) &&
    parent.left === reference &&
    [ts.SyntaxKind.AmpersandAmpersandToken, ts.SyntaxKind.BarBarToken].includes(parent.operatorToken.kind)
  );
}

// An auth function that returns or branches on `decoded.exp > now` accepts any unsigned token with a
// future expiry, so there the expiry is the access decision rather than housekeeping, unless the function
// also verifies the token.
function isHousekeepingRead(claim: PropertyAccessExpression, isVerified: () => boolean) {
  if (!harmlessClaims.has(claim.name.text)) return false;
  if (claim.name.text === 'header') return true;
  let current: Node = claim;
  while (
    ts.isParenthesizedExpression(current.parent) ||
    ts.isBinaryExpression(current.parent) ||
    ts.isPrefixUnaryExpression(current.parent) ||
    ts.isConditionalExpression(current.parent) ||
    ts.isAsExpression(current.parent) ||
    ts.isNonNullExpression(current.parent)
  )
    current = current.parent;
  const decides =
    ts.isReturnStatement(current.parent) || ts.isArrowFunction(current.parent) || ts.isIfStatement(current.parent);
  return !decides || !insideAuthFunction(claim) || isVerified();
}

// `decode(token, { complete: true })` nests the claims under `payload`: `decoded.payload.exp` reads a
// housekeeping claim, and `!decoded.payload` only tests that the claims are there.
function completePayloadUse(
  reference: Node,
  isVerified: (claim: PropertyAccessExpression) => boolean,
): 'claim' | 'checked' | undefined {
  const parent = reference.parent;
  if (!ts.isPropertyAccessExpression(parent) || parent.expression !== reference || parent.name.text !== 'payload')
    return undefined;
  const outer = parent.parent;
  if (
    ts.isPropertyAccessExpression(outer) &&
    outer.expression === parent &&
    isHousekeepingRead(outer, () => isVerified(outer))
  )
    return 'claim';
  return isTruthinessCheck(parent) ? 'checked' : undefined;
}

// 'harmless' when only housekeeping claims are read, 'trusted' when the value reaches an access
// decision.
function classifyDecode(call: CallExpression, scope: Node, context: SecurityRuleContext) {
  const site = valueSite(call);
  const tokenText = call.arguments[0].getText();
  // jwt-decode or jose `decodeJwt` in client code holds no key to verify with, so an expiry check there
  // is a convenience, not an access decision.
  const decodeModule = libraryInfo(call, context)?.module;
  const isClientJwtDecode =
    (decodeModule === 'jwt-decode' || decodeModule === jose) && isClientSideFile(context.sourceFile, context.checker);
  const isVerified = (claim: PropertyAccessExpression) =>
    isVerifiedForClaim(claim, scope, tokenText, isClientJwtDecode, context);
  const siteClaim = site.claim;
  if (siteClaim) return isHousekeepingRead(siteClaim, () => isVerified(siteClaim)) ? 'harmless' : 'other';
  if (site.assignedTo) return requestUserTarget.test(site.assignedTo) ? 'trusted' : 'other';
  if (!site.variable) return 'other';
  let wholeValueUsed = false;
  let trusted = false;
  let truthinessChecked = false;
  let claimRead = false;
  for (const reference of referencesOf(site.variable, scope, context.checker)) {
    const parent = reference.parent;
    if (
      ts.isPropertyAccessExpression(parent) &&
      parent.expression === reference &&
      isHousekeepingRead(parent, () => isVerified(parent))
    ) {
      claimRead = true;
      continue;
    }
    const payloadUse = completePayloadUse(reference, isVerified);
    if (payloadUse === 'claim') {
      claimRead = true;
      continue;
    }
    if (isTruthinessCheck(reference) || payloadUse === 'checked') {
      truthinessChecked = true;
      continue;
    }
    wholeValueUsed = true;
    if (isAssignedToRequestUser(reference) || isDatabaseFilterUse(reference)) trusted = true;
  }
  if (trusted) return 'trusted';
  // `if (decoded)` on its own is the access decision; next to an `exp` read it is a guard around
  // that read.
  return wholeValueUsed || (truthinessChecked && !claimRead) ? 'other' : 'harmless';
}

function checkJwtDecode(call: CallExpression, context: SecurityRuleContext) {
  if (!call.arguments.length || !fileMentions(context.sourceFile, jwtLibraries)) return;
  if (/\.[jt]sx$/.test(context.sourceFile.fileName)) return;
  if (!isDecodeCall(call, context)) return;
  const scope = enclosingFunction(call) ?? context.sourceFile;
  if (isVerifiedInside(scope, call.arguments[0].getText(), call.getStart(), context)) return;
  if (isTokenSignedHere(call.arguments[0], context)) return;
  const usage = classifyDecode(call, scope, context);
  if (usage === 'harmless') return;
  if (usage === 'trusted' || insideAuthFunction(call))
    return context.report(call, 'jwt-decode-for-auth', messages.decode);
  context.report(
    call,
    'jwt-decode-for-auth',
    messages.decode,
    'The decoded claims are not clearly used for an access decision here.',
  );
}

// `const token = jwt.sign(...); jwt.decode(token)`: reading back a token this code just signed
// trusts nothing new.
function isTokenSignedHere(argument: Expression, context: SecurityRuleContext) {
  const token = ts.skipOuterExpressions(argument);
  if (!ts.isIdentifier(token)) return false;
  const declaration = context.checker.getSymbolAtLocation(token)?.valueDeclaration;
  if (!declaration || !ts.isVariableDeclaration(declaration) || !(declaration.parent.flags & ts.NodeFlags.Const))
    return false;
  let initializer = declaration.initializer && ts.skipOuterExpressions(declaration.initializer);
  if (initializer && ts.isAwaitExpression(initializer)) initializer = ts.skipOuterExpressions(initializer.expression);
  if (!initializer || !ts.isCallExpression(initializer)) return false;
  const info = libraryInfo(initializer, context);
  const module = info?.module;
  return (
    !!info &&
    module !== undefined &&
    signLibraries.includes(module) &&
    signNames.has(info.method ?? info.exported ?? '')
  );
}

interface OptionsArgument {
  opaque?: boolean;
  literal?: ObjectLiteralExpression;
}

function optionsArgument(call: CallExpression, optionsIndex: number, context: SecurityRuleContext): OptionsArgument {
  const argument = call.arguments[optionsIndex];
  if (!argument || isFunctionExpressionLike(argument)) return {};
  const resolved = resolveConstant(argument, context.checker);
  if (!ts.isObjectLiteralExpression(resolved) || hasSpread(resolved)) return { opaque: true };
  return { literal: resolved };
}

const verifyOptionsInspectionLimit = 400;

function isolatedVerifyOptions(expression: Expression, context: SecurityRuleContext): Expression | undefined {
  if (!ts.isIdentifier(expression)) return expression;
  const declaration = context.checker.getSymbolAtLocation(expression)?.valueDeclaration;
  if (!declaration || !ts.isVariableDeclaration(declaration) || !ts.isIdentifier(declaration.name)) return;
  const list = declaration.parent;
  if (!ts.isVariableDeclarationList(list) || !(list.flags & ts.NodeFlags.Const)) return;
  const statement = list.parent;
  if (!ts.isVariableStatement(statement)) return;
  const scope = statement.parent;
  if (!ts.isBlock(scope) && (scope !== context.sourceFile || !ts.isExternalModule(context.sourceFile))) return;
  if (statement.modifiers?.some((modifier) => modifier.kind === ts.SyntaxKind.ExportKeyword)) return;
  if (expression.pos < declaration.end || !isWithin(expression, scope)) return;

  // A const protects its binding. Another reference can still mutate or expose its object.
  // Check spelling as well as binding so a shorthand escape cannot hide behind its property symbol.
  const binding = declaration.name;
  const name = expression.text;
  let budget = verifyOptionsInspectionLimit;
  function uncertain(node: Node): true | undefined {
    if (--budget < 0) return true;
    if (ts.isIdentifier(node) && node !== binding && node !== expression && node.text === name) return true;
    return ts.forEachChild(node, uncertain);
  }
  if (!uncertain(scope)) return unwrapExpression(declaration.initializer);
}

function keyLooksAsymmetric(keyNode: Expression, context: SecurityRuleContext) {
  const key = ts.skipOuterExpressions(keyNode);
  if (isFunctionExpressionLike(key)) return true;
  if (ts.isCallExpression(key)) return key.expression.getText().endsWith('readFileSync');
  if (ts.isIdentifier(key)) {
    const declaration = context.checker.getSymbolAtLocation(key)?.valueDeclaration;
    if (declaration && ts.isFunctionDeclaration(declaration)) return true;
    if (declaration && ts.isParameter(declaration) && declaration.type && ts.isFunctionTypeNode(declaration.type))
      return true;
    if (
      declaration &&
      ts.isVariableDeclaration(declaration) &&
      declaration.initializer &&
      isFunctionExpressionLike(declaration.initializer)
    )
      return true;
  }
  return asymmetricKeyName.test(key.getText());
}

// `jwt.verify(token, key, cb)`: a function in the last position is the callback, not the options.
function isCallbackArgument(call: CallExpression, index: number, checker: CheckerAdapter) {
  const argument = call.arguments[index];
  if (!argument || index !== call.arguments.length - 1) return false;
  const value = unwrapExpression(argument);
  if (isFunctionExpressionLike(value)) return true;
  if (!ts.isIdentifier(value)) return false;
  return checker.getTypeAtLocation(value).getCallSignatures().length > 0;
}

// The options literal when it provably leaves `algorithms` unset: isolated from other writes, with no
// spread.
function unpinnedOptions(argument: Expression, context: SecurityRuleContext): ObjectLiteralExpression | undefined {
  const options = isolatedVerifyOptions(unwrapExpression(argument), context);
  if (
    !options ||
    !ts.isObjectLiteralExpression(options) ||
    hasSpread(options) ||
    isEffectivelySet(options, 'algorithms', context.checker) !== false
  )
    return;
  return options;
}

function checkJwtVerify(call: CallExpression, context: SecurityRuleContext) {
  checkJsonwebtokenVerify(call, context);
  checkNestJwtVerify(call, context);
  checkJwtStrategy(call, context);
}

// `jwtService.verify(token, options)` merges `options` over the module's `verifyOptions`, so it is
// unpinned only when the registration of its module is known to set no `algorithms` either.
function checkNestJwtVerify(call: CallExpression, context: SecurityRuleContext) {
  if (!call.arguments.length || !fileMentions(context.sourceFile, [nestJwt])) return;
  const info = libraryInfo(call, context);
  if (info?.module !== nestJwt || info.exported !== 'JwtService' || !nestVerifyNames.has(info.method ?? '')) return;
  const argument = call.arguments[1];
  const options = argument && unpinnedOptions(argument, context);
  if (argument && !options) return;
  const moduleOptions = injectedModuleOptions(call, context);
  if (moduleOptions?.verifyAlgorithms !== false) return;
  const publicKey = (options && findProperty(options, 'publicKey')) || moduleOptions.publicKey;
  context.report(
    call,
    'jwt-verify-without-algorithms',
    messages.nestVerify,
    publicKey ? undefined : sharedSecretReason,
  );
}

// passport-jwt hands its options to jsonwebtoken `verify`, `algorithms` included.
function checkJwtStrategy(node: CallExpression | NewExpression, context: SecurityRuleContext) {
  const argument = passportJwtOptions(node, context);
  const options = argument && unpinnedOptions(argument, context);
  if (!options) return;
  // `secretOrKeyProvider` looks the key up per token, as JWKS clients do for public keys.
  const key = propertyValue(options, 'secretOrKey', context.checker);
  const reason = !key || keyLooksAsymmetric(key, context) ? undefined : sharedSecretReason;
  context.report(node, 'jwt-verify-without-algorithms', messages.strategyVerify, reason);
}

function checkJsonwebtokenVerify(call: CallExpression, context: SecurityRuleContext) {
  if (call.arguments.length < 2 || !fileMentions(context.sourceFile, ['jsonwebtoken'])) return;
  if (libraryFunction(call, context, ['jsonwebtoken']) !== 'verify') return;
  const argument = call.arguments[2];
  if (argument && !isCallbackArgument(call, 2, context.checker) && !unpinnedOptions(argument, context)) return;
  const reason = keyLooksAsymmetric(call.arguments[1], context) ? undefined : sharedSecretReason;
  const algorithm = signingAlgorithm(call, context);
  context.report(
    call,
    'jwt-verify-without-algorithms',
    messages.verify,
    reason,
    algorithm ? { signingAlgorithm: algorithm, signingSourceHash: signingSourceHash(context.sourceFile) } : undefined,
  );
}

function isNoneLiteral(node: Node) {
  return ts.isStringLiteralLike(node) && node.text.toLowerCase() === noneAlgorithm;
}

function checkJwtNone(property: PropertyAssignment, context: SecurityRuleContext) {
  const name = propertyKeyName(property.name);
  const value = ts.skipOuterExpressions(property.initializer);
  if (name === 'algorithms' && ts.isArrayLiteralExpression(value)) {
    const none = value.elements.find(isNoneLiteral);
    if (none) context.report(none, 'jwt-none-algorithm', messages.none);
    return;
  }
  // `algorithm: 'none'` is only a signing option when the object is handed to a sign call.
  if (name !== 'algorithm' || !isNoneLiteral(value)) return;
  const call = ts.findAncestor(property, ts.isCallExpression);
  if (!call || !call.arguments.includes(property.parent)) return;
  if (/^sign(?:Async|Sync)?$/.test(calleeName(call) ?? '') || isFastJwtFactory(call, 'createSigner', context))
    context.report(value, 'jwt-none-algorithm', messages.none);
}

// jose `UnsecuredJWT` is the `none` algorithm under another name. Client code may build one for a
// local preview; on a server it issues or accepts unsigned tokens.
function checkUnsecuredJwt(call: CallExpression, context: SecurityRuleContext) {
  if (!isUnsecuredJwtDecode(call, context) && !joseBuilderCall(call, 'UnsecuredJWT', 'encode', context)) return;
  if (isClientSideFile(context.sourceFile, context.checker)) return;
  context.report(call, 'jwt-none-algorithm', messages.unsecured);
}

function propertyValue(object: ObjectLiteralExpression, name: string, checker: CheckerAdapter): Expression | undefined {
  const property = findProperty(object, name);
  if (!property) return;
  if (ts.isPropertyAssignment(property)) return property.initializer;
  const declaration = checker.getShorthandAssignmentValueSymbol(property)?.valueDeclaration;
  if (declaration && ts.isVariableDeclaration(declaration) && declaration.parent.flags & ts.NodeFlags.Const)
    return declaration.initializer;
  return property.name;
}

function moduleArray(metadata: ObjectLiteralExpression, key: string, checker: CheckerAdapter): readonly Expression[] {
  const value = propertyValue(metadata, key, checker);
  const array = value && resolveConstant(value, checker);
  return array && ts.isArrayLiteralExpression(array) ? array.elements : [];
}

type JwtModuleRegistration = CallExpression & { expression: PropertyAccessExpression };

function isJwtModuleRegistration(expression: Expression, checker: CheckerAdapter): expression is JwtModuleRegistration {
  if (!ts.isCallExpression(expression) || !ts.isPropertyAccessExpression(expression.expression)) return false;
  const { expression: receiver, name } = expression.expression;
  if (name.text !== 'register' && name.text !== 'registerAsync') return false;
  const namespace = ts.isPropertyAccessExpression(receiver) && receiver.name.text === 'JwtModule';
  const binding = importedFrom(namespace ? receiver.expression : receiver, checker);
  return binding?.module === nestJwt && binding.exported === (namespace ? '*' : 'JwtModule');
}

// A direct synchronous registration is the only one whose options can be read.
function registrationOptions(
  metadata: ObjectLiteralExpression,
  providers: readonly Expression[],
  context: SecurityRuleContext,
): ObjectLiteralExpression | undefined {
  const imports = moduleArray(metadata, 'imports', context.checker);
  if (imports.some(ts.isSpreadElement) || providers.some(ts.isSpreadElement)) return;
  for (const provider of providers) {
    const token = ts.isObjectLiteralExpression(provider)
      ? propertyValue(provider, 'provide', context.checker)
      : provider;
    const binding = importedFrom(token, context.checker);
    if (binding?.module === nestJwt && binding.exported === 'JwtService') return;
  }
  const registrations = imports.filter((expression): expression is JwtModuleRegistration =>
    isJwtModuleRegistration(expression, context.checker),
  );
  const [registration] = registrations;
  if (registrations.length !== 1 || registration.expression.name.text !== 'register') return;
  return optionsArgument(registration, 0, context).literal;
}

// The nested `signOptions` or `verifyOptions` literal; null when the registration leaves it out.
function nestedOptions(options: ObjectLiteralExpression, key: string, checker: CheckerAdapter) {
  const nested = propertyValue(options, key, checker);
  if (!nested) return null;
  const literal = resolveConstant(nested, checker);
  return ts.isObjectLiteralExpression(literal) && !hasSpread(literal) ? literal : undefined;
}

function registrationExpiry(options: ObjectLiteralExpression, checker: CheckerAdapter): boolean | undefined {
  const signOptions = nestedOptions(options, 'signOptions', checker);
  if (!signOptions) return signOptions === null ? false : undefined;
  const expiry = propertyValue(signOptions, 'expiresIn', checker);
  if (!expiry) return false;
  const value = resolveConstant(expiry, checker);
  if (ts.isStringLiteralLike(value) || ts.isNumericLiteral(value)) return true;
}

function registrationVerifyAlgorithms(options: ObjectLiteralExpression, checker: CheckerAdapter) {
  const verifyOptions = nestedOptions(options, 'verifyOptions', checker);
  if (!verifyOptions) return verifyOptions === null ? false : undefined;
  return isEffectivelySet(verifyOptions, 'algorithms', checker);
}

function moduleJwtOptions(
  metadata: ObjectLiteralExpression,
  providers: readonly Expression[],
  context: SecurityRuleContext,
): ModuleJwtOptions {
  const options = registrationOptions(metadata, providers, context);
  if (!options) return {};
  return {
    expiry: registrationExpiry(options, context.checker),
    verifyAlgorithms: registrationVerifyAlgorithms(options, context.checker),
    publicKey: Boolean(propertyValue(options, 'publicKey', context.checker)),
  };
}

// A provider listed in modules that disagree keeps only what they agree on.
function agreedOptions(previous: ModuleJwtOptions, next: ModuleJwtOptions): ModuleJwtOptions {
  return {
    expiry: previous.expiry === next.expiry ? next.expiry : undefined,
    verifyAlgorithms: previous.verifyAlgorithms === next.verifyAlgorithms ? next.verifyAlgorithms : undefined,
    publicKey: previous.publicKey === next.publicKey ? next.publicKey : undefined,
  };
}

function recordModuleOptions(
  expression: Expression,
  context: SecurityRuleContext,
  result: Map<SymbolAdapter, ModuleJwtOptions>,
) {
  if (!ts.isCallExpression(expression) || libraryFunction(expression, context, ['@nestjs/common']) !== 'Module') return;
  const { literal: metadata } = optionsArgument(expression, 0, context);
  if (!metadata) return;
  const providers = moduleArray(metadata, 'providers', context.checker);
  const controllers = moduleArray(metadata, 'controllers', context.checker);
  const options = moduleJwtOptions(metadata, providers, context);
  for (const provider of [...providers, ...controllers].filter(ts.isIdentifier)) {
    const symbol = context.checker.getSymbolAtLocation(provider);
    if (!symbol) continue;
    const original = symbol.flags & ts.SymbolFlags.Alias ? context.checker.getAliasedSymbol(symbol) : symbol;
    const previous = result.get(original);
    result.set(original, previous ? agreedOptions(previous, options) : options);
  }
}

function moduleOptionsByProvider(context: SecurityRuleContext): Map<SymbolAdapter, ModuleJwtOptions> {
  const cached = moduleOptionsCache.get(context.program);
  if (cached) return cached;
  const result = new Map<SymbolAdapter, ModuleJwtOptions>();
  for (const sourceFile of context.program.getSourceFiles?.() ?? context.program.getToolingSourceFiles?.() ?? []) {
    if (sourceFile.isDeclarationFile || !fileMentions(sourceFile, ['@nestjs/common'])) continue;
    for (const statement of sourceFile.statements.filter(ts.isClassDeclaration)) {
      for (const { expression } of ts.getDecorators(statement) ?? []) {
        recordModuleOptions(expression, context, result);
      }
    }
  }
  moduleOptionsCache.set(context.program, result);
  return result;
}

function injectedModuleOptions(call: CallExpression, context: SecurityRuleContext): ModuleJwtOptions | undefined {
  const callee = ts.skipOuterExpressions(call.expression);
  if (!context.program || !ts.isPropertyAccessExpression(callee)) return;
  const receiver = ts.skipOuterExpressions(callee.expression);
  if (!ts.isPropertyAccessExpression(receiver) || receiver.expression.kind !== ts.SyntaxKind.ThisKeyword) return;
  const declaration = context.checker.getSymbolAtLocation(receiver.name)?.valueDeclaration;
  if (!declaration || !ts.isParameter(declaration) || !ts.isConstructorDeclaration(declaration.parent)) return;
  if ((ts.getDecorators(declaration) ?? []).length) return;
  const owner = declaration.parent.parent;
  const enclosingClass = ts.findAncestor(call, (node: Node) => ts.isClassLike(node));
  if (!owner.name || owner !== enclosingClass) return;
  const ownerSymbol = context.checker.getSymbolAtLocation(owner.name);
  return ownerSymbol ? moduleOptionsByProvider(context).get(ownerSymbol) : undefined;
}

// The literal sets an expiry claim after its last spread, to a value that cannot be `undefined`.
function setsExpiryClaim(payload: ObjectLiteralExpression, checker: CheckerAdapter, claims = expiryClaims) {
  const lastSpread = payload.properties.findLastIndex((property) => ts.isSpreadAssignment(property));
  return payload.properties.slice(lastSpread + 1).some((property) => {
    if (!ts.isPropertyAssignment(property) && !ts.isShorthandPropertyAssignment(property)) return false;
    if (!claims.includes(propertyKeyName(property.name) ?? '')) return false;
    const value = ts.isPropertyAssignment(property) ? property.initializer : property.name;
    const branches = ts.isConditionalExpression(value) ? [value.whenTrue, value.whenFalse] : [value];
    if (branches.some((branch) => ts.skipOuterExpressions(branch).getText() === 'undefined')) return false;
    const type = checker.getTypeAtLocation(value);
    const members = type.isUnion() && type.types ? type.types : [type];
    return !members.some((member) => member.flags & (ts.TypeFlags.Undefined | ts.TypeFlags.Void));
  });
}

// `payload.exp = ...` set on the payload identifier earlier in the same function before signing.
function assignsExpiryBeforeCall(
  call: CallExpression,
  payloadArgument: Expression,
  checker: CheckerAdapter,
  claims = expiryClaims,
): boolean {
  const target = ts.skipOuterExpressions(payloadArgument);
  if (!ts.isIdentifier(target)) return false;
  const scope = enclosingFunction(call) ?? call.getSourceFile();
  const callStart = call.getStart();
  return referencesOf(target, scope, checker).some((reference) => {
    if (reference.getStart() >= callStart) return false;
    const access = reference.parent;
    if (!ts.isPropertyAccessExpression(access) || access.expression !== reference) return false;
    if (!claims.includes(access.name.text)) return false;
    const assignment = access.parent;
    if (
      !ts.isBinaryExpression(assignment) ||
      assignment.left !== access ||
      assignment.operatorToken.kind !== ts.SyntaxKind.EqualsToken
    ) {
      return false;
    }
    const assigned = ts.skipOuterExpressions(assignment.right);
    return !(ts.isIdentifier(assigned) && assigned.text === 'undefined');
  });
}

function checkJwtSign(call: CallExpression, context: SecurityRuleContext) {
  checkJsonwebtokenSign(call, context);
  checkJoseSign(call, context);
  checkFastJwtSigner(call, context);
}

// `new SignJWT(payload)....sign(key)` with no `setExpirationTime` link in the one chain.
function checkJoseSign(call: CallExpression, context: SecurityRuleContext) {
  const chain = joseBuilderCall(call, 'SignJWT', 'sign', context);
  if (!chain || chain.links.includes('setExpirationTime')) return;
  const [payloadArgument] = chain.construction.arguments ?? [];
  if (!payloadArgument) return context.report(call, 'jwt-sign-without-expiry', messages.joseExpiry);
  if (assignsExpiryBeforeCall(call, payloadArgument, context.checker, standardExpiryClaims)) return;
  const payload = resolveConstant(payloadArgument, context.checker);
  if (ts.isObjectLiteralExpression(payload) && setsExpiryClaim(payload, context.checker, standardExpiryClaims)) return;
  const opaque = !ts.isObjectLiteralExpression(payload) || hasSpread(payload);
  context.report(call, 'jwt-sign-without-expiry', messages.joseExpiry, opaque ? opaquePayloadReason : undefined);
}

// The payload is an object literal that sets no expiry claim before the call.
function payloadLacksExpiry(call: CallExpression, context: SecurityRuleContext) {
  const [payloadArgument] = call.arguments;
  if (!payloadArgument || assignsExpiryBeforeCall(call, payloadArgument, context.checker, standardExpiryClaims))
    return false;
  const payload = resolveConstant(payloadArgument, context.checker);
  return (
    ts.isObjectLiteralExpression(payload) &&
    !hasSpread(payload) &&
    !setsExpiryClaim(payload, context.checker, standardExpiryClaims)
  );
}

// The calls a fast-jwt signer makes: `createSigner(o)(payload)`, or every use of an unexported const it
// is bound to. Undefined when the signer escapes, since a payload elsewhere may carry `exp`.
function signerCalls(factory: CallExpression, context: SecurityRuleContext): CallExpression[] | undefined {
  const parent = factory.parent;
  if (ts.isCallExpression(parent) && parent.expression === factory) return [parent];
  if (!ts.isVariableDeclaration(parent) || parent.initializer !== factory || !ts.isIdentifier(parent.name)) return;
  const statement = parent.parent.parent;
  if (!(parent.parent.flags & ts.NodeFlags.Const) || !ts.isVariableStatement(statement)) return;
  if (statement.modifiers?.some((modifier) => modifier.kind === ts.SyntaxKind.ExportKeyword)) return;
  const calls: CallExpression[] = [];
  for (const reference of referencesOf(parent.name, context.sourceFile, context.checker)) {
    const use = reference.parent;
    if (!ts.isCallExpression(use) || use.expression !== reference) return;
    calls.push(use);
  }
  return calls;
}

// fast-jwt `createSigner` with no `expiresIn`, whose signer is only ever given payloads without `exp`.
function checkFastJwtSigner(call: CallExpression, context: SecurityRuleContext) {
  if (!isFastJwtFactory(call, 'createSigner', context)) return;
  const options = optionsArgument(call, 0, context);
  if (options.opaque || (options.literal && findProperty(options.literal, 'expiresIn'))) return;
  const calls = signerCalls(call, context);
  if (!calls?.length || !calls.every((signing) => payloadLacksExpiry(signing, context))) return;
  context.report(call, 'jwt-sign-without-expiry', messages.expiry);
}

function checkJsonwebtokenSign(call: CallExpression, context: SecurityRuleContext) {
  if (!call.arguments.length || !fileMentions(context.sourceFile, signLibraries)) return;
  const info = libraryInfo(call, context);
  const name = info?.method ?? info?.exported;
  const nestService =
    info?.module === nestJwt && info.exported === 'JwtService' && name !== undefined && signNames.has(name);
  if (!nestService && !(info?.module === 'jsonwebtoken' && name === 'sign' && call.arguments.length >= 2)) return;
  const options = optionsArgument(call, nestService ? 1 : 2, context);
  if (options.opaque || (options.literal && findProperty(options.literal, 'expiresIn'))) return;
  const moduleExpiry = nestService ? injectedModuleOptions(call, context)?.expiry : false;
  if (moduleExpiry === true) return;
  if (assignsExpiryBeforeCall(call, call.arguments[0], context.checker)) return;
  const payload = resolveConstant(call.arguments[0], context.checker);
  if (ts.isStringLiteralLike(payload) || ts.isTemplateExpression(payload)) return;
  if (ts.isObjectLiteralExpression(payload) && setsExpiryClaim(payload, context.checker)) return;
  if (!ts.isObjectLiteralExpression(payload) || hasSpread(payload))
    return context.report(call, 'jwt-sign-without-expiry', messages.expiry, opaquePayloadReason);
  if (!findProperty(payload, 'exp')) {
    const hasCustomTimestamp = Boolean(findProperty(payload, 'createdAt'));
    const reason = hasCustomTimestamp
      ? 'The payload carries an application-level timestamp (`expiresAt` or `createdAt`); confirm the verifier enforces expiry.'
      : moduleExpiry === undefined
        ? 'The injected JwtService might inherit an expiry from its module.'
        : undefined;
    context.report(call, 'jwt-sign-without-expiry', messages.expiry, reason);
  }
}

export { checkJwtDecode, checkJwtVerify, checkJwtNone, checkJwtSign, checkJwtStrategy, checkUnsecuredJwt };
