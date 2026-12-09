// Disabled TLS verification and weak or misused ciphers.
import { createRequire } from 'node:module';
import path from 'node:path';
import { ts } from '../../performance/engine/compiler.js';
import { noteUnreadable } from '../../shared/reporting/coverage-notes.js';
import { effectiveProperty, isUnshadowedGlobal, staticMemberName } from '../../shared/analysis/ast-semantics.js';
import {
  fileMentions,
  libraryFunction,
  resolveConstant,
  propertyKeyName,
  findProperty,
  referencesOf,
} from './shared.js';
import { enclosingBranches } from '../exposure/literals.js';
import { bodyOf } from '../declarations.js';
import { importedFrom } from '../bindings.js';
import type {
  ArrowFunction,
  BinaryExpression,
  CallExpression,
  Expression,
  FunctionDeclaration,
  FunctionExpression,
  Identifier,
  MethodDeclaration,
  NewExpression,
  Node,
  ObjectLiteralElementLike,
  ObjectLiteralExpression,
  PropertyAssignment,
  ShorthandPropertyAssignment,
  SourceFile,
  VariableDeclaration,
} from 'typescript';
import type { CheckerAdapter, SecurityRuleContext } from '../../shared/types.js';
import { parseJsonFile } from '../../shared/system/read-json.js';

const verificationOptions = new Set(['rejectUnauthorized', 'strictSSL']);
const tlsEnvironmentVariable = 'NODE_TLS_REJECT_UNAUTHORIZED';
const brokenCipher = /^(?:des|des-ede|rc4|rc2|bf)|-ecb$/i;
const cipherFunctions = new Set(['createCipher', 'createDecipher', 'createCipheriv', 'createDecipheriv']);
const tlsMessage =
  'TLS certificate verification is turned off. Enable verification, connect using a host name covered by the server certificate, and configure the trusted CA if it is private.';
const tlsServerMessage =
  'TLS client certificate verification is turned off on a server requesting client certificates. Enable verification unless unauthenticated or self-signed client certificates are intentionally accepted.';

// An operator opt-in such as `process.env.PG_SSL_ALLOW_SELF_SIGNED === 'true'` or
// `config.get('ALLOW_SELF_SIGNED')`.
const selfSignedOptIn =
  /ALLOW_SELF_SIGNED|ALLOW_INSECURE|ALLOW_UNAUTHORIZED|SKIP_TLS_VERIFY|INSECURE_SKIP_VERIFY|IGNORE_SSL|IGNORE_TLS|ACCEPT_INVALID_CERTS|accept_invalid_certs|ignoreSSLIssues|allowUnauthorized/i;
const loopbackCondition = /\b(?:localhost|127\.0\.0\.1|::1|isLoopback)/i;
// Options through which a caller asks for unverified connections.
const callerOptInName =
  /^(?:ignore(?:HTTPS|SSL|TLS|Cert|Certificate)Errors|insecure|allowInsecure(?:TLS|SSL)?|(?:skip|disable|no)(?:TLS|SSL|Cert)(?:Verification|Verify|Checks?)?)$/i;
const callerOptOutName =
  /^(?:rejectUnauthorized|strictSSL|verify(?:TLS|SSL|Cert|Certificate|ServerCertificate|PeerCertificate|Identity))$/i;
const userOptionReason =
  'Disabled only when a caller sets an explicit option; confirm the option is off by default and documented as insecure.';
// libpq `sslmode` values that encrypt without verifying the certificate.
const unverifiedSslModes = new Set(['require', 'prefer', 'allow', 'no-verify']);

// `mode === 'require' || mode === 'prefer'`: only comparisons of one value with unverified libpq
// modes.
function isUnverifiedSslModeTest(condition: Expression) {
  const comparisons: Expression[] = [];
  (function collect(node: Expression): void {
    const expression = ts.skipOuterExpressions(node);
    if (ts.isBinaryExpression(expression) && expression.operatorToken.kind === ts.SyntaxKind.BarBarToken) {
      collect(expression.left);
      collect(expression.right);
    } else comparisons.push(expression);
  })(condition);
  const comparedValues = new Set<string>();
  for (const comparison of comparisons) {
    if (!ts.isBinaryExpression(comparison)) return false;
    const operator = comparison.operatorToken.kind;
    if (operator !== ts.SyntaxKind.EqualsEqualsEqualsToken && operator !== ts.SyntaxKind.EqualsEqualsToken)
      return false;
    const literal = ts.skipOuterExpressions(comparison.right);
    if (!ts.isStringLiteralLike(literal) || !unverifiedSslModes.has(literal.text)) return false;
    comparedValues.add(ts.skipOuterExpressions(comparison.left).getText());
  }
  return comparedValues.size === 1;
}

// The override is reached only through an explicit opt-in: a self-signed flag tested without
// negation or alternatives, or a branch for the libpq modes that by definition skip verification.
function isExplicitOptIn(node: Node) {
  for (const { condition, branch } of enclosingBranches(node)) {
    if (branch !== 'true') continue;
    const text = condition.getText();
    if (selfSignedOptIn.test(text) && !/!|\|\|/.test(text)) return true;
    if (loopbackCondition.test(text) && !/!/.test(text)) return true;
    if (isUnverifiedSslModeTest(condition)) return true;
  }
  for (let current: Node | undefined = node.parent; current; current = current.parent) {
    if (ts.isCaseClause(current) && selfSignedOptIn.test(current.expression.getText())) return true;
  }
  return false;
}

type CallableWithBody = FunctionDeclaration | FunctionExpression | ArrowFunction | MethodDeclaration;

function calleeFunction(callee: Expression, checker: CheckerAdapter): CallableWithBody | undefined {
  const target = ts.skipOuterExpressions(callee);
  const symbolNode = ts.isIdentifier(target) ? target : ts.isPropertyAccessExpression(target) ? target.name : undefined;
  if (!symbolNode) return;
  let symbol = checker.getSymbolAtLocation(symbolNode);
  if (symbol && symbol.flags & ts.SymbolFlags.Alias) symbol = checker.getAliasedSymbol(symbol);
  const declaration = symbol?.declarations?.[0];
  if (!declaration) return;
  if (ts.isFunctionDeclaration(declaration) || ts.isMethodDeclaration(declaration)) {
    return declaration.body ? declaration : undefined;
  }
  // A `let`/`var` helper may be reassigned to a mutator before the call.
  if (
    ts.isVariableDeclaration(declaration) &&
    declaration.initializer &&
    ts.isVariableDeclarationList(declaration.parent) &&
    declaration.parent.flags & ts.NodeFlags.Const
  ) {
    const init = ts.skipOuterExpressions(declaration.initializer);
    if ((ts.isArrowFunction(init) || ts.isFunctionExpression(init)) && init.body) return init;
  }
}

// `arguments[0]` reaches the caller's object without naming the parameter. Arrow functions
// share the `arguments` of their enclosing function, so they are searched too.
function usesArgumentsObject(body: Node): boolean {
  return !!ts.forEachChild(body, function visit(node): boolean | undefined {
    if (ts.isIdentifier(node) && node.text === 'arguments') return true;
    if (ts.isFunctionLike(node) && !ts.isArrowFunction(node)) return;
    return ts.forEachChild(node, visit);
  });
}

function calleeMutatesOption(
  call: CallExpression,
  argIndex: number,
  optionName: string,
  checker: CheckerAdapter,
  visited: Set<Node>,
): boolean {
  const fn = calleeFunction(call.expression, checker);
  if (!fn) return true;
  const parameter = fn.parameters[argIndex];
  if (!parameter || parameter.dotDotDotToken || !ts.isIdentifier(parameter.name)) return true;
  if (!ts.isArrowFunction(fn) && fn.body && usesArgumentsObject(fn.body)) return true;
  return hasUncertainPropertyUse(parameter.name, fn, optionName, checker, visited);
}

function hasUncertainPropertyUse(
  parameterName: Identifier,
  scope: Node,
  optionName: string,
  checker: CheckerAdapter,
  visited = new Set<Node>(),
): boolean {
  if (visited.has(scope) || visited.size >= 3) return true;
  visited.add(scope);
  try {
    return referencesOf(parameterName, scope, checker).some((reference) => {
      let use: Node = reference;
      while (ts.isOuterExpression(use.parent)) use = use.parent;
      if (ts.isAssignmentTarget(use)) return true;

      const access = use.parent;
      if (ts.isCallExpression(access) && access.expression !== use) {
        const argIndex = access.arguments.findIndex((argument) => argument === use);
        return argIndex < 0 || calleeMutatesOption(access, argIndex, optionName, checker, visited);
      }
      if (!(ts.isPropertyAccessExpression(access) || ts.isElementAccessExpression(access)) || access.expression !== use)
        return true;
      use = access;
      while (ts.isOuterExpression(use.parent)) use = use.parent;
      if (ts.isCallExpression(use.parent) && use.parent.expression === use) return true;
      const key = staticMemberName(access);
      return (
        (key === optionName || key === undefined) && (ts.isAssignmentTarget(use) || ts.isDeleteExpression(use.parent))
      );
    });
  } finally {
    visited.delete(scope);
  }
}

function callerOptionName(expression: Expression, checker: CheckerAdapter) {
  const value = ts.skipOuterExpressions(expression);
  const member = ts.isPropertyAccessExpression(value) || ts.isElementAccessExpression(value);
  const receiver = member ? ts.skipOuterExpressions(value.expression) : value;
  if (!ts.isIdentifier(receiver)) return;
  const declaration = checker.getSymbolAtLocation(receiver)?.declarations?.[0];
  if (!declaration || !ts.isParameter(declaration) || !ts.isIdentifier(declaration.name) || declaration.initializer)
    return;
  const name = member ? staticMemberName(value) : receiver.text;
  if (name === undefined || (!callerOptInName.test(name) && !callerOptOutName.test(name))) return;
  const uncertain = member
    ? hasUncertainPropertyUse(declaration.name, declaration.parent, name, checker)
    : referencesOf(declaration.name, declaration.parent, checker).some((reference) => {
        let use: Node = reference;
        while (ts.isOuterExpression(use.parent)) use = use.parent;
        return ts.isAssignmentTarget(use);
      });
  return uncertain ? undefined : name;
}

function booleanLiteral(expression: Expression) {
  const kind = ts.skipOuterExpressions(expression).kind;
  if (kind === ts.SyntaxKind.TrueKeyword) return true;
  if (kind === ts.SyntaxKind.FalseKeyword) return false;
}

// A falsey verification option may be omitted. Only a comparison can establish explicit false.
function requiresCallerOptIn(condition: Expression, truthy: boolean, checker: CheckerAdapter): boolean {
  const value = ts.skipOuterExpressions(condition);
  if (ts.isPrefixUnaryExpression(value) && value.operator === ts.SyntaxKind.ExclamationToken)
    return requiresCallerOptIn(value.operand, !truthy, checker);
  if (ts.isBinaryExpression(value)) {
    const operator = value.operatorToken.kind;
    if (operator === ts.SyntaxKind.AmpersandAmpersandToken || operator === ts.SyntaxKind.BarBarToken) {
      const left = requiresCallerOptIn(value.left, truthy, checker);
      const right = requiresCallerOptIn(value.right, truthy, checker);
      const bothRequired = truthy === (operator === ts.SyntaxKind.BarBarToken);
      return bothRequired ? left && right : left || right;
    }
    if (
      (operator === ts.SyntaxKind.EqualsEqualsEqualsToken && truthy) ||
      (operator === ts.SyntaxKind.ExclamationEqualsEqualsToken && !truthy)
    ) {
      const left = booleanLiteral(value.left);
      const expected = left ?? booleanLiteral(value.right);
      if (expected === undefined) return false;
      const option = callerOptionName(left === undefined ? value.left : value.right, checker);
      return option !== undefined && (expected ? callerOptInName : callerOptOutName).test(option);
    }
    return false;
  }
  const option = callerOptionName(value, checker);
  return truthy && option !== undefined && callerOptInName.test(option);
}

function isGuardedByUserOption(node: Node, checker: CheckerAdapter) {
  for (const { condition, branch } of enclosingBranches(node))
    if (requiresCallerOptIn(condition, branch === 'true', checker)) return true;
  return false;
}

function reportTlsOverride(node: Node, context: SecurityRuleContext, message = tlsMessage) {
  if (isExplicitOptIn(node)) return;
  if (context.fileContext.underNonProductionGuard(node))
    return context.report(node, 'tls-verification-disabled', message, 'Disabled only outside production.');
  if (isGuardedByUserOption(node, context.checker))
    return context.report(node, 'tls-verification-disabled', message, userOptionReason);
  context.report(node, 'tls-verification-disabled', message);
}

// mysql2's 3.16+ v3 client opts out of hostname checks unless verifyIdentity is explicitly enabled.
// An omitted option needs a known driver version; an explicit false is visible in the source
// itself.
const resolveFrom = createRequire(import.meta.url);

function mysql2OmitsIdentityByDefault(sourceFile: SourceFile): boolean {
  try {
    const manifest = resolveFrom.resolve('mysql2/package.json', { paths: [path.dirname(sourceFile.fileName)] });
    const { name, version }: { name?: string; version?: string } = parseJsonFile(manifest);
    const release = /^3\.(\d+)\.\d+$/.exec(version ?? '');
    return name === 'mysql2' && !!release && Number(release[1]) >= 16;
  } catch (error) {
    // An uninstalled mysql2 is expected; an installed one whose manifest cannot be read leaves the
    // version unknown.
    if (error instanceof Error)
      noteUnreadable({
        error,
        location: 'the mysql2 version',
        consequence: 'skipped its hostname-check rule',
        absentCodes: ['MODULE_NOT_FOUND'],
      });
    return false;
  }
}

// The boolean a `name: value` or shorthand `name` property provably holds, through constants.
function settingValue(property: PropertyAssignment | ShorthandPropertyAssignment, checker: CheckerAdapter) {
  if (ts.isPropertyAssignment(property)) return booleanLiteral(resolveConstant(property.initializer, checker));
  const declaration = checker.getShorthandAssignmentValueSymbol(property)?.valueDeclaration;
  if (!declaration || !ts.isVariableDeclaration(declaration) || !(declaration.parent.flags & ts.NodeFlags.Const))
    return;
  return declaration.initializer && booleanLiteral(resolveConstant(declaration.initializer, checker));
}

// A later property or literal spread of the same object turns the setting back on.
function isSetTrueLater(
  property: PropertyAssignment | ShorthandPropertyAssignment,
  key: string,
  checker: CheckerAdapter,
) {
  const effective = effectiveProperty(property.parent, key);
  if (effective === undefined || effective === 'unknown') return false;
  if (!ts.isPropertyAssignment(effective) && !ts.isShorthandPropertyAssignment(effective)) return false;
  return settingValue(effective, checker) === true;
}

// Whether a replacement leaves this setting nothing to report: true, a false one that is reported where
// it is written (which a computed key is not), or no value, which keeps verification on.
function isSafeReplacement(replacement: ObjectLiteralElementLike, checker: CheckerAdapter) {
  if (ts.isSetAccessorDeclaration(replacement)) return true;
  if (ts.isShorthandPropertyAssignment(replacement)) return settingValue(replacement, checker) !== undefined;
  if (!ts.isPropertyAssignment(replacement)) return false;
  const value = ts.skipOuterExpressions(replacement.initializer);
  if (ts.isVoidExpression(value) || (ts.isIdentifier(value) && isUnshadowedGlobal(value, 'undefined', checker)))
    return true;
  const known = settingValue(replacement, checker);
  return known === true || (known === false && propertyKeyName(replacement.name) !== undefined);
}

// `{ ...{ rejectUnauthorized: false }, rejectUnauthorized: true }`: an object the literal is spread
// into replaces the setting, so this property never takes effect.
function isReplacedByEnclosingObject(
  property: PropertyAssignment | ShorthandPropertyAssignment,
  key: string,
  checker: CheckerAdapter,
) {
  let value: Node = property.parent;
  for (;;) {
    while (ts.isOuterExpression(value.parent)) value = value.parent;
    if (!ts.isSpreadAssignment(value.parent)) return false;
    const enclosing = value.parent.parent;
    const effective = effectiveProperty(enclosing, key);
    if (effective && effective !== 'unknown' && effective !== property && isSafeReplacement(effective, checker))
      return true;
    value = enclosing;
  }
}

function inlineOptions(node: Node) {
  const object = ts.skipOuterExpressions(node);
  if (!ts.isObjectLiteralExpression(object)) return;
  const names = new Set<string>();
  for (const property of object.properties) {
    if (!ts.isPropertyAssignment(property) && !ts.isShorthandPropertyAssignment(property)) return;
    const name = propertyKeyName(property.name);
    if (name === undefined || name === '__proto__' || names.has(name)) return;
    names.add(name);
  }
  return object;
}

function explicitlyFalse(property: PropertyAssignment | ShorthandPropertyAssignment | undefined) {
  return (
    property &&
    ts.isPropertyAssignment(property) &&
    ts.skipOuterExpressions(property.initializer).kind === ts.SyntaxKind.FalseKeyword
  );
}

function checkMysqlTls(call: CallExpression, context: SecurityRuleContext) {
  if (!call.arguments[0] || !fileMentions(context.sourceFile, ['mysql2'])) return;
  const options = inlineOptions(call.arguments[0]);
  const ssl = options && findProperty(options, 'ssl');
  if (!ssl || !ts.isPropertyAssignment(ssl)) return;
  const callee = ts.skipOuterExpressions(call.expression);
  if (ts.isPropertyAccessExpression(callee) && !ts.isIdentifier(ts.skipOuterExpressions(callee.expression))) return;
  const factory = libraryFunction(call, context, ['mysql2', 'mysql2/promise']);
  if (factory !== 'createConnection' && factory !== 'createPool') return;
  const value = ts.skipOuterExpressions(ssl.initializer);
  for (const branch of ts.isConditionalExpression(value) ? [value.whenTrue, value.whenFalse] : [value]) {
    const tls = inlineOptions(branch);
    if (!tls) continue;
    const verification = findProperty(tls, 'rejectUnauthorized');
    // `checkTlsProperty` reports disabled verification, which leaves no certificate to match a host
    // against.
    if (verification && settingValue(verification, context.checker) === false) continue;
    const identity = findProperty(tls, 'verifyIdentity');
    if (identity ? !explicitlyFalse(identity) : !mysql2OmitsIdentityByDefault(context.sourceFile)) continue;
    reportTlsOverride(
      identity ?? tls,
      context,
      'This mysql2 TLS configuration skips server hostname verification. Check that the database hostname matches its trusted certificate before enabling ssl.verifyIdentity.',
    );
  }
}

function isExported(declaration: VariableDeclaration) {
  const statement = declaration.parent.parent;
  return (
    ts.isVariableStatement(statement) &&
    (ts.getModifiers(statement) ?? []).some((modifier) => modifier.kind === ts.SyntaxKind.ExportKeyword)
  );
}

// `{ ...base, rejectUnauthorized: true }`: the spread object sets the key itself after `base`.
function overridesSpread(
  reference: Identifier,
  key: string,
  acceptsOverride?: (property: ReturnType<typeof effectiveProperty>) => boolean,
) {
  const spread = reference.parent;
  if (!ts.isSpreadAssignment(spread) || spread.expression !== reference) return false;
  const effective = effectiveProperty(spread.parent, key);
  return (
    effective !== undefined &&
    effective !== 'unknown' &&
    effective.parent === spread.parent &&
    (acceptsOverride?.(effective) ?? true)
  );
}

// `const base = { rejectUnauthorized: false }` whose every use is a spread that sets the option
// again, so the value never reaches a connection.
function isOverriddenAtEveryUse(
  property: PropertyAssignment | ShorthandPropertyAssignment,
  key: string,
  context: SecurityRuleContext,
  acceptsOverride?: (property: ReturnType<typeof effectiveProperty>) => boolean,
) {
  const object = property.parent;
  if (effectiveProperty(object, key) !== property) return false;
  let value: Node = object;
  while (ts.isOuterExpression(value.parent)) value = value.parent;
  const declaration = value.parent;
  if (
    !ts.isVariableDeclaration(declaration) ||
    declaration.initializer !== value ||
    !ts.isIdentifier(declaration.name) ||
    !(declaration.parent.flags & ts.NodeFlags.Const) ||
    isExported(declaration)
  )
    return false;
  const references = referencesOf(declaration.name, context.sourceFile, context.checker);
  return references.length > 0 && references.every((reference) => overridesSpread(reference, key, acceptsOverride));
}

function isTlsServerCall(call: CallExpression, context: SecurityRuleContext): boolean {
  if (libraryFunction(call, context, ['node:tls', 'tls', 'node:https', 'https']) === 'createServer') return true;
  return libraryFunction(call, context, ['node:http2', 'http2']) === 'createSecureServer';
}

function isServerOptionsArgument(node: Node, context: SecurityRuleContext): boolean {
  let current: Node = node;
  while (ts.isOuterExpression(current.parent)) current = current.parent;
  const parent = current.parent;
  return Boolean(ts.isCallExpression(parent) && parent.arguments[0] === current && isTlsServerCall(parent, context));
}

function tlsServerRole(
  object: ObjectLiteralExpression,
  context: SecurityRuleContext,
): 'no-client-cert' | 'client-cert' | undefined {
  let isServer = isServerOptionsArgument(object, context);
  if (!isServer) {
    let value: Node = object;
    while (ts.isOuterExpression(value.parent)) value = value.parent;
    const declaration = value.parent;
    if (
      ts.isVariableDeclaration(declaration) &&
      declaration.initializer === value &&
      ts.isIdentifier(declaration.name) &&
      Boolean(declaration.parent.flags & ts.NodeFlags.Const) &&
      !isExported(declaration)
    ) {
      const references = referencesOf(declaration.name, context.sourceFile, context.checker);
      isServer = references.length > 0 && references.every((reference) => isServerOptionsArgument(reference, context));
    }
  }
  if (!isServer) return;
  const requestCert = effectiveProperty(object, 'requestCert');
  if (requestCert === 'unknown') return;
  if (requestCert === undefined) return 'no-client-cert';
  if (!ts.isPropertyAssignment(requestCert) && !ts.isShorthandPropertyAssignment(requestCert)) return;
  const value = settingValue(requestCert, context.checker);
  if (value === false) return 'no-client-cert';
  if (value === true) return 'client-cert';
}

function checkTlsProperty(property: PropertyAssignment | ShorthandPropertyAssignment, context: SecurityRuleContext) {
  const key = propertyKeyName(property.name);
  if (key === undefined || !verificationOptions.has(key)) return;
  if (settingValue(property, context.checker) !== false || isSetTrueLater(property, key, context.checker)) return;
  if (isReplacedByEnclosingObject(property, key, context.checker) || isOverriddenAtEveryUse(property, key, context))
    return;
  if (key === 'rejectUnauthorized') {
    const role = tlsServerRole(property.parent, context);
    if (role === 'no-client-cert') return;
    if (role === 'client-cert') return reportTlsOverride(property, context, tlsServerMessage);
  }
  reportTlsOverride(property, context);
}

function checkTlsHostnameVerification(agent: NewExpression, context: SecurityRuleContext) {
  const optionsArgument = agent.arguments?.[0];
  if (!optionsArgument || !fileMentions(context.sourceFile, ['checkServerIdentity'])) return;
  const options = ts.skipOuterExpressions(optionsArgument);
  if (!ts.isObjectLiteralExpression(options)) return;
  const constructor = context.libraryCall(agent);
  if (constructor?.module !== 'https' || (constructor.method ?? constructor.exported) !== 'Agent') return;
  const property = effectiveProperty(options, 'checkServerIdentity', { guardSpreadGetters: true });
  if (!property || property === 'unknown') return;
  const callback = ts.isPropertyAssignment(property) ? ts.skipOuterExpressions(property.initializer) : property;
  if (!ts.isMethodDeclaration(callback) && !ts.isArrowFunction(callback) && !ts.isFunctionExpression(callback)) return;
  if (
    ts.canHaveModifiers(callback) &&
    ts.getModifiers(callback)?.some(({ kind }) => kind === ts.SyntaxKind.AsyncKeyword)
  )
    return;
  if ('asteriskToken' in callback && callback.asteriskToken) return;
  const body = bodyOf(callback);
  if (!body || !ts.isBlock(body)) return;
  const [first, last] = body.statements;
  if (!first || !ts.isExpressionStatement(first) || body.statements.length > 2) return;
  if (last && (!ts.isReturnStatement(last) || last.expression)) return;
  const call = ts.skipOuterExpressions(first.expression);
  if (!ts.isCallExpression(call) || call.arguments.length !== 2) return;
  if (libraryFunction(call, context, ['tls']) !== 'checkServerIdentity') return;
  const reason = context.fileContext.underNonProductionGuard(agent)
    ? 'Hostname verifier is ignored outside production.'
    : undefined;
  context.report(
    call,
    'tls-verification-disabled',
    'This HTTPS agent discards the built-in hostname verification result. Return the result or handle the verification error so a hostname mismatch is rejected.',
    reason,
  );
}

function environmentVariableName(target: Node) {
  const expression = ts.skipOuterExpressions(target);
  const access = ts.isPropertyAccessExpression(expression)
    ? { object: expression.expression, key: expression.name.text }
    : ts.isElementAccessExpression(expression) && ts.isStringLiteralLike(expression.argumentExpression)
      ? { object: expression.expression, key: expression.argumentExpression.text }
      : undefined;
  return access && /^process\.env$/.test(access.object.getText()) ? access.key : undefined;
}

function isZero(node: Node) {
  const value = ts.skipOuterExpressions(node);
  return (
    (ts.isStringLiteralLike(value) && value.text === '0') || (ts.isNumericLiteral(value) && Number(value.text) === 0)
  );
}

function checkTlsAssignment(assignment: BinaryExpression, context: SecurityRuleContext) {
  if (assignment.operatorToken.kind !== ts.SyntaxKind.EqualsToken) return;
  const target = ts.skipOuterExpressions(assignment.left);
  if (environmentVariableName(target) === tlsEnvironmentVariable) {
    if (isZero(assignment.right)) reportTlsOverride(assignment, context);
    return;
  }
  if (
    ts.isPropertyAccessExpression(target) &&
    verificationOptions.has(target.name.text) &&
    ts.skipOuterExpressions(assignment.right).kind === ts.SyntaxKind.FalseKeyword
  )
    reportTlsOverride(assignment, context);
}

// Node's `Buffer`: the global or the export of node:buffer, not a local class of that name.
function isNodeBuffer(receiver: Expression, checker: CheckerAdapter) {
  if (isUnshadowedGlobal(receiver, 'Buffer', checker)) return true;
  const binding = importedFrom(receiver, checker);
  return binding?.module === 'buffer' && binding.exported === 'Buffer';
}

// A fixed IV: a string literal, `Buffer.alloc(...)`, or `Buffer.from(<literal>, ...)`.
function isStaticInitializationVector(node: Expression, context: SecurityRuleContext) {
  const value = resolveConstant(node, context.checker);
  if (ts.isStringLiteralLike(value)) return true;
  if (!ts.isCallExpression(value) || !ts.isPropertyAccessExpression(value.expression)) return false;
  const { expression: receiver, name } = value.expression;
  if (!isNodeBuffer(receiver, context.checker)) return false;
  if (name.text === 'alloc') return true;
  const source = value.arguments[0] && ts.skipOuterExpressions(value.arguments[0]);
  return (
    name.text === 'from' &&
    Boolean(source) &&
    (ts.isStringLiteralLike(source) ||
      (ts.isArrayLiteralExpression(source) && source.elements.every((element) => ts.isNumericLiteral(element))))
  );
}

const aesKeyWrapAlgorithm = /^(?:id-)?aes(?:128|192|256)-wrap$/i;

function isRfc3394DefaultIv(node: Expression, context: SecurityRuleContext) {
  const value = resolveConstant(node, context.checker);
  if (!ts.isCallExpression(value) || !ts.isPropertyAccessExpression(value.expression)) return false;
  const { expression: receiver, name } = value.expression;
  if (!ts.isIdentifier(receiver) || receiver.text !== 'Buffer') return false;
  if (name.text === 'alloc') {
    const size = value.arguments[0] && ts.skipOuterExpressions(value.arguments[0]);
    const fill = value.arguments[1] && ts.skipOuterExpressions(value.arguments[1]);
    return (
      Boolean(size && ts.isNumericLiteral(size) && Number(size.text) === 8) &&
      Boolean(fill && ts.isNumericLiteral(fill) && Number(fill.text) === 0xa6)
    );
  }
  if (name.text !== 'from') return false;
  const source = value.arguments[0] && ts.skipOuterExpressions(value.arguments[0]);
  const encoding = value.arguments[1] && ts.skipOuterExpressions(value.arguments[1]);
  if (
    source &&
    ts.isStringLiteralLike(source) &&
    encoding &&
    ts.isStringLiteralLike(encoding) &&
    encoding.text.toLowerCase() === 'hex'
  ) {
    return source.text.toLowerCase() === 'a6a6a6a6a6a6a6a6';
  }
  if (!source || !ts.isArrayLiteralExpression(source)) return false;
  return (
    source.elements.length === 8 &&
    source.elements.every((element) => ts.isNumericLiteral(element) && Number(element.text) === 0xa6)
  );
}

function weaknessOf(name: string, call: CallExpression, context: SecurityRuleContext): string | undefined {
  if (name === 'createCipher' || name === 'createDecipher')
    return 'the deprecated `' + name + '` derives its key without a salt and uses no IV';
  const algorithmNode = call.arguments[0] && resolveConstant(call.arguments[0], context.checker);
  const algorithm = algorithmNode && ts.isStringLiteralLike(algorithmNode) ? algorithmNode.text : undefined;
  if (algorithm && brokenCipher.test(algorithm))
    return /-ecb$/i.test(algorithm)
      ? 'ECB mode encrypts equal blocks to equal output'
      : `${algorithm} is a broken or outdated cipher`;
  if (call.arguments[2] && isStaticInitializationVector(call.arguments[2], context)) {
    if (algorithm && aesKeyWrapAlgorithm.test(algorithm) && isRfc3394DefaultIv(call.arguments[2], context))
      return undefined;
    return 'a fixed IV makes equal messages encrypt identically';
  }
}

function checkCipher(call: CallExpression, context: SecurityRuleContext) {
  if (!fileMentions(context.sourceFile, ['crypto'])) return;
  const name = libraryFunction(call, context, ['crypto']);
  if (!name || !cipherFunctions.has(name)) return;
  const reason = weaknessOf(name, call, context);
  if (reason)
    context.report(
      call,
      'insecure-cipher',
      `This cipher setup is weak (${reason}). Use \`aes-256-gcm\` with a random 12-byte IV per message.`,
    );
}

export {
  checkTlsProperty,
  checkTlsAssignment,
  checkTlsHostnameVerification,
  checkMysqlTls,
  checkCipher,
  reportTlsOverride,
  settingValue,
  isOverriddenAtEveryUse,
  isStaticInitializationVector,
};
