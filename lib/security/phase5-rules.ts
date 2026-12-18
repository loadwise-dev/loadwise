// Phase 5 security rules: Next.js Server Actions, SSRF redirect bypass, VM sandbox escape,
// weak JWT secret literals, unbounded GraphQL batching, and cookie auth without CSRF.
import { ts } from '../shared/analysis/compiler.js';
import { checkExpressCookieAuthCsrf } from './cookie-csrf.js';
import { checkFrameworkCookieAuthCsrf } from './cookie-csrf-frameworks.js';
import { checkSsrfRedirectCall } from './redirect-settings.js';
import {
  isUnshadowedGlobal,
  resolveImportedBinding,
  resolveRequiredModule,
  staticMemberName,
  unwrapExpression,
} from '../shared/analysis/ast-semantics.js';
import { constantDeclaration } from './request-forgery/shared.js';
import { effectiveDataProperty, isFullyLiteral } from './exposure/literals.js';
import { findLexicalDeclaration } from './lexical-declaration.js';
import { checkMercuriusBatching } from './mercurius-batching.js';
import { checkRouteActions } from './route-action-routes.js';
import { exportedLocal } from './taint/meta-framework-sources.js';
import { hasVmMemberReplacement } from './vm-module-members.js';
import { fixedXmlParser } from './vm-xml-parser.js';
import { checkUnsafeEvalLibraryCall } from './unsafe-eval-libraries.js';
import { passportJwtOptions } from './auth-crypto/jwt-libraries.js';
import { mayChangeBeforeUse } from './auth-crypto/value-changes.js';
import { fileMentions, resolveConstant } from './auth-crypto/shared.js';
import type {
  ArrowFunction,
  CallExpression,
  Expression,
  FunctionDeclaration,
  FunctionExpression,
  NewExpression,
  Node,
  ObjectLiteralElementLike,
  ObjectLiteralExpression,
  SourceFile,
  Statement,
} from 'typescript';
import type { SecurityRuleContext } from '../shared/types.js';
import type { SecurityCheck } from './types/security-check.js';

type FunctionNode = FunctionDeclaration | FunctionExpression | ArrowFunction;

const AUTH_CALL_PATTERN =
  /^(?:getSession|getServerSession|auth|currentUser|requireAuth|verifySession|getAuth|requireSession|requireUser|authenticate|authorize|validateSession|verifyAuth|ensureAuth|checkAuth|withAuth)$/i;
const AUTH_HOC_PATTERN = /^(?:withAuth|authAction|authenticatedAction|protectedAction)$/i;
const PUBLIC_AUTH_ACTION_PATTERN =
  /^(?:log[-_]?in|sign[-_]?(?:in|up)|register|forgot[-_]?password|reset[-_]?password)(?:user|account)?(?:with[a-z]+)?(?:action)?$/i;
// A read name alone cannot establish that the action is safe to expose.
const READ_ACTION_PATTERN = /^(?:get|list|search|find|fetch|load|read|query|count)(?:[A-Z_]|$)/;
const READ_METHODS = new Set(['findMany', 'findFirst', 'findUnique', 'findOne', 'findAll', 'count', 'aggregate']);
// An action that is itself a credential check (`verifyPassword`) is reachable before any session.
const CREDENTIAL_CHECK_ACTION_PATTERN =
  /^(?:verify|check|validate)\w*(?:Password|Passcode|Pin|Otp|Code|Token|Grant)(?:Action)?$/;
const CREDENTIAL_CHECK_ACTION_REASON =
  'The action is itself a credential check that visitors reach before signing in. Confirm it limits attempts and returns nothing private.';
// A verification helper that receives one of the action's own arguments (`verifyGrant(grant)`).
const CREDENTIAL_VERIFY_CALL_PATTERN = /^verify\w*(?:Password|Token|Grant|Jwt|Signature|Credential)$/;
const CREDENTIAL_VERIFY_CALL_REASON =
  'The action verifies a credential passed as its argument. Confirm that check gates everything the action returns or changes.';
const READ_ACTION_REASON = 'This action appears read-only. Confirm that its response contains only public data.';
const VM_UNSAFE_METHODS = new Set(['runInNewContext', 'runInThisContext', 'runInContext', 'compileFunction']);
const VM_CONSTRUCTORS = new Set(['Script', 'SourceTextModule']);
const VM2_CLASSES = new Set(['NodeVM', 'VM']);
const JWT_WEAK_TOKENS = ['secret', 'password', 'changeme', '123456', 'default', 'testkey', 'qwerty'];
const GRAPHQL_FACTORIES = new Set(['createYoga', 'graphqlHTTP']);
const GRAPHQL_LIMIT_PATTERN = /(?:depthLimit|complexity|costAnalysis|queryComplexity|maxBatchSize|batchLimit)/i;
function unwrapExpr(expr: Expression | undefined): Expression | undefined {
  let current = expr;
  while (current && (ts.isParenthesizedExpression(current) || ts.isAsExpression(current))) {
    current = current.expression;
  }
  return current;
}

function getCalleeName(call: CallExpression | NewExpression): string | undefined {
  const callee = unwrapExpr(call.expression);
  if (!callee) return undefined;
  if (ts.isIdentifier(callee)) return callee.text;
  if (ts.isPropertyAccessExpression(callee)) return callee.name.text;
  return undefined;
}

function getCalleeObjectName(call: CallExpression | NewExpression): string | undefined {
  const callee = unwrapExpr(call.expression);
  if (!callee || !ts.isPropertyAccessExpression(callee)) return undefined;
  const target = unwrapExpr(callee.expression);
  return target && ts.isIdentifier(target) ? target.text : undefined;
}

function getStringLiteral(expr: Expression | undefined): string | undefined {
  const unwrapped = unwrapExpr(expr);
  if (!unwrapped) return undefined;
  if (ts.isStringLiteral(unwrapped) || ts.isNoSubstitutionTemplateLiteral(unwrapped)) return unwrapped.text;
  return undefined;
}

function isStaticStringLike(expr: Expression | undefined): boolean {
  const unwrapped = unwrapExpr(expr);
  if (!unwrapped) return false;
  if (ts.isStringLiteral(unwrapped) || ts.isNoSubstitutionTemplateLiteral(unwrapped)) return true;
  if (ts.isBinaryExpression(unwrapped) && unwrapped.operatorToken.kind === ts.SyntaxKind.PlusToken) {
    return isStaticStringLike(unwrapped.left) && isStaticStringLike(unwrapped.right);
  }
  return false;
}

function resolveConstString(expr: Expression | undefined, sourceFile: SourceFile, depth = 0): string | undefined {
  const direct = getStringLiteral(expr);
  if (direct !== undefined) return direct;
  const unwrapped = unwrapExpr(expr);
  if (!unwrapped || !ts.isIdentifier(unwrapped) || depth > 3) return undefined;
  const binding = findLexicalDeclaration(unwrapped);
  if (!binding || binding.kind !== 'const') return undefined;
  return resolveConstString(binding.initializer, sourceFile, depth + 1);
}

function getProperty(obj: ObjectLiteralExpression, name: string): Expression | undefined {
  for (const prop of obj.properties) {
    if (ts.isPropertyAssignment(prop)) {
      const key = ts.isIdentifier(prop.name)
        ? prop.name.text
        : ts.isStringLiteral(prop.name)
          ? prop.name.text
          : undefined;
      if (key === name) return prop.initializer;
    } else if (ts.isShorthandPropertyAssignment(prop) && prop.name.text === name) {
      return prop.name;
    }
  }
  return undefined;
}

function isBooleanLiteral(expr: Expression | undefined, expected: boolean): boolean {
  const unwrapped = unwrapExpr(expr);
  if (!unwrapped) return false;
  return expected ? unwrapped.kind === ts.SyntaxKind.TrueKeyword : unwrapped.kind === ts.SyntaxKind.FalseKeyword;
}

function hasDirective(statements: readonly Statement[], directive: string): boolean {
  for (const stmt of statements) {
    if (!ts.isExpressionStatement(stmt)) break;
    const text = getStringLiteral(stmt.expression);
    if (text === undefined) break;
    if (text === directive) return true;
  }
  return false;
}

function hasAsyncModifier(node: Node): boolean {
  if (!ts.canHaveModifiers(node)) return false;
  const mods = ts.getModifiers(node);
  return Boolean(mods?.some((m) => m.kind === ts.SyntaxKind.AsyncKeyword));
}

function hasExportModifier(node: Node): boolean {
  if (!ts.canHaveModifiers(node)) return false;
  const mods = ts.getModifiers(node);
  return Boolean(mods?.some((m) => m.kind === ts.SyntaxKind.ExportKeyword));
}

function containsAuthCall(root: Node): boolean {
  let found = false;
  (function visit(node: Node): void {
    if (found) return;
    if (ts.isCallExpression(node)) {
      const name = getCalleeName(node);
      if (name && AUTH_CALL_PATTERN.test(name)) {
        found = true;
        return;
      }
    }
    ts.forEachChild(node, visit);
  })(root);
  return found;
}

function callsVerifierOnParameter(fn: FunctionNode): boolean {
  const body = fn.body;
  if (!body) return false;
  const parameterNames = new Set(
    fn.parameters.flatMap((parameter) => (ts.isIdentifier(parameter.name) ? [parameter.name.text] : [])),
  );
  let found = false;
  (function visit(node: Node): void {
    if (found) return;
    if (ts.isCallExpression(node)) {
      const name = getCalleeName(node);
      const passesParameter = node.arguments.some((argument) => {
        const value = unwrapExpr(argument);
        return value !== undefined && ts.isIdentifier(value) && parameterNames.has(value.text);
      });
      if (name && CREDENTIAL_VERIFY_CALL_PATTERN.test(name) && passesParameter) found = true;
    }
    ts.forEachChild(node, visit);
  })(body);
  return found;
}

function isWrappedInAuthHoc(fn: FunctionNode): boolean {
  const parent = fn.parent;
  if (!parent || !ts.isCallExpression(parent)) return false;
  const name = getCalleeName(parent);
  return Boolean(name && AUTH_HOC_PATTERN.test(name));
}

function actionName(fn: FunctionNode): string | undefined {
  if (fn.name) return fn.name.text;
  const parent = fn.parent;
  return parent && ts.isVariableDeclaration(parent) && ts.isIdentifier(parent.name) ? parent.name.text : undefined;
}

function hasUnverifiedCall(root: Node): boolean {
  function visit(node: Node): boolean {
    // A declaration by itself runs no code. Invoking a helper still requires verification.
    if (ts.isFunctionLike(node)) return false;
    if (ts.isCallExpression(node)) {
      const callee = unwrapExpression(node.expression);
      if (!ts.isPropertyAccessExpression(callee) || !READ_METHODS.has(callee.name.text)) return true;
    }
    return ts.forEachChild(node, (child) => visit(child) || undefined) ?? false;
  }
  return visit(root);
}

function separateActionExports(sourceFile: SourceFile, context: SecurityRuleContext): Set<Node> {
  const declarations = new Set<Node>();
  function addLocal(reference: Node) {
    const declaration = exportedLocal(reference, context.checker)?.valueDeclaration;
    if (declaration) declarations.add(declaration);
  }
  for (const statement of sourceFile.statements) {
    if (ts.isExportAssignment(statement) && !statement.isExportEquals) {
      const value = unwrapExpression(statement.expression);
      if (ts.isIdentifier(value)) addLocal(value);
      else declarations.add(value);
    }
    if (!ts.isExportDeclaration(statement) || statement.isTypeOnly || statement.moduleSpecifier) continue;
    const clause = statement.exportClause;
    if (!clause || !ts.isNamedExports(clause)) continue;
    for (const entry of clause.elements) {
      if (!entry.isTypeOnly) addLocal(entry.propertyName ?? entry.name);
    }
  }
  return declarations;
}

function checkServerActionNode(fn: FunctionNode, exports: Set<Node> | undefined, context: SecurityRuleContext): void {
  if (!hasAsyncModifier(fn)) return;
  const name = actionName(fn) ?? '';
  if (isWrappedInAuthHoc(fn) || PUBLIC_AUTH_ACTION_PATTERN.test(name)) return;
  const fnUseServer = Boolean(fn.body && ts.isBlock(fn.body) && hasDirective(fn.body.statements, 'use server'));
  if (!fnUseServer) {
    if (!exports) return;
    const isDirectExport = hasExportModifier(fn) || exports.has(fn);
    const parent = fn.parent;
    const isVarExport =
      parent &&
      ts.isVariableDeclaration(parent) &&
      parent.parent?.parent &&
      ts.isVariableStatement(parent.parent.parent) &&
      (hasExportModifier(parent.parent.parent) || exports.has(parent));
    if (!isDirectExport && !isVarExport) return;
  }
  if (fn.body && containsAuthCall(fn.body)) return;
  const appearsReadOnly = READ_ACTION_PATTERN.test(name) && fn.body && !hasUnverifiedCall(fn.body);
  context.report(
    fn,
    'server-action-missing-auth',
    'Exported Next.js Server Action has no authentication or session verification. Verify the caller session (e.g. `auth()`, `getServerSession()`, or `requireAuth()`) before returning private data or mutating state.',
    (CREDENTIAL_CHECK_ACTION_PATTERN.test(name) && CREDENTIAL_CHECK_ACTION_REASON) ||
      (callsVerifierOnParameter(fn) && CREDENTIAL_VERIFY_CALL_REASON) ||
      (appearsReadOnly ? READ_ACTION_REASON : undefined),
  );
}

function checkServerActions(sourceFile: SourceFile, context: SecurityRuleContext): void {
  const fileUseServer = hasDirective(sourceFile.statements, 'use server');
  if (!fileUseServer && !sourceFile.text.includes('use server')) return;
  const actionExports = fileUseServer ? separateActionExports(sourceFile, context) : undefined;
  (function visit(node: Node): void {
    if (ts.isFunctionDeclaration(node) || ts.isFunctionExpression(node) || ts.isArrowFunction(node)) {
      checkServerActionNode(node, actionExports, context);
    }
    ts.forEachChild(node, visit);
  })(sourceFile);
}

function resolveVmBinding(node: CallExpression | NewExpression, context: SecurityRuleContext) {
  const callee = unwrapExpression(node.expression);
  if (!ts.isPropertyAccessExpression(callee) && !ts.isElementAccessExpression(callee)) {
    return resolveImportedBinding(callee, context.checker);
  }
  const member = staticMemberName(callee);
  if (!member || !(VM_CONSTRUCTORS.has(member) || VM2_CLASSES.has(member) || VM_UNSAFE_METHODS.has(member))) return;
  const receiverExpression = unwrapExpression(callee.expression);
  const receiver =
    resolveImportedBinding(receiverExpression, context.checker) ??
    resolveRequiredModule(receiverExpression, context.checker);
  if (receiver?.exported !== 'default' && receiver?.exported !== '*') return;
  if (
    (receiver.module === 'vm' || receiver.module === 'vm2') &&
    hasVmMemberReplacement(node, receiverExpression, member, context.checker)
  ) {
    return;
  }
  return { module: receiver.module, exported: member };
}

// A single static parser call can receive untrusted data without executing it as JavaScript.
// Keep it visible for review, since the parser itself can still execute code.
const parserCall =
  /^([\w$]+)((?:\.[\w$]+)*\.(?:parse|parseString|fromString))\(\s*([\w$]+)(?:\s*,\s*\{\s*([\w$]+)\s*\})?\s*\);?$/;

function parserInput(code: string | undefined, sandbox: Expression, context: SecurityRuleContext) {
  const match = code && parserCall.exec(code.trim());
  if (!match) return;
  const scope = resolveConstant(sandbox, context.checker);
  if (!ts.isObjectLiteralExpression(scope) || !isFullyLiteral(scope)) return;
  const [, receiverName, method, inputName, optionName] = match;
  const receiver = effectiveDataProperty(scope, receiverName)?.value;
  const input = effectiveDataProperty(scope, inputName)?.value;
  if (!receiver || !input || context.taint.trace(receiver, 'code') || !context.taint.trace(input, 'code')) return;
  if (method !== '.XmlDocument.fromString' || scope.properties.length !== (optionName ? 3 : 2)) return 'unknown';
  if (optionName) {
    const option = effectiveDataProperty(scope, optionName)?.value;
    if (optionName !== 'option' || !option || context.taint.trace(option, 'code')) return 'unknown';
  }
  return fixedXmlParser(receiver, sandbox, context) ? 'xml' : 'unknown';
}

function checkVmCall(node: CallExpression | NewExpression, context: SecurityRuleContext): void {
  // Avoid resolving bindings in files that cannot reference a VM module; cached per file, since this
  // runs on every call.
  if (!fileMentions(context.sourceFile, ['vm'])) return;
  const binding = resolveVmBinding(node, context);
  // Instance methods take context or options where module functions take code.
  if (!binding?.exported) return;
  const { exported: calleeName } = binding;

  if (ts.isNewExpression(node) && binding.module === 'vm2' && VM2_CLASSES.has(calleeName)) {
    context.report(
      node,
      'vm-sandbox-escape',
      '`vm2` (`NodeVM`/`VM`) has known critical sandbox escape vulnerabilities. Remove `vm2` and use an OS-level sandbox or `isolated-vm`.',
    );
    return;
  }

  if (binding.module !== 'vm') return;
  if (ts.isNewExpression(node) ? !VM_CONSTRUCTORS.has(calleeName) : !VM_UNSAFE_METHODS.has(calleeName)) return;

  const codeArg = node.arguments?.[0];
  const contextArg =
    calleeName === 'runInNewContext' || calleeName === 'runInContext' ? node.arguments?.[1] : undefined;
  const code = unwrapExpr(codeArg);
  const initializer =
    code && ts.isIdentifier(code) ? constantDeclaration(code, context.checker)?.initializer : undefined;
  const trace =
    (codeArg && context.taint.trace(codeArg, 'code')) ?? (contextArg && context.taint.trace(contextArg, 'code'));
  if (!trace && (isStaticStringLike(code) || isStaticStringLike(initializer))) return;
  const parser = trace && contextArg && parserInput(getStringLiteral(initializer ?? code), contextArg, context);
  if (trace && parser) {
    return context.report(
      node,
      'vm-sandbox-escape',
      'This fixed VM script forwards untrusted data to a parser. Check that the parser cannot execute it as code.',
      parser === 'xml'
        ? 'The fixed script passes data to libxml2-wasm as XML. Review external entity and resource limits separately.'
        : undefined,
      { taint: trace },
    );
  }

  context.report(
    node,
    'vm-sandbox-escape',
    'Node `vm` is not a security sandbox: executing dynamic code or untrusted context objects allows sandbox escape and host RCE.',
    trace
      ? undefined
      : 'The analysis could not trace the code or context to an untrusted source. Verify who supplies it.',
    trace ? { taint: trace } : undefined,
  );
}

function isWeakJwtSecret(secret: string): boolean {
  if (secret.startsWith('-----BEGIN ')) return false;
  if (secret.length < 32) return true;
  const lower = secret.toLowerCase();
  if (JWT_WEAK_TOKENS.some((tok) => lower.includes(tok))) return true;
  return new Set(secret).size < 6;
}

// `encoder.encode('...')`, also through `const key = new TextEncoder().encode('...')`.
function extractEncodedSecret(expr: Expression | undefined, context: SecurityRuleContext): string | undefined {
  const unwrapped = unwrapExpr(expr);
  if (!unwrapped) return undefined;
  const binding = ts.isIdentifier(unwrapped) ? findLexicalDeclaration(unwrapped) : undefined;
  const value = binding?.kind === 'const' ? unwrapExpr(binding.initializer) : unwrapped;
  if (!value || !ts.isCallExpression(value) || getCalleeName(value) !== 'encode')
    return resolveConstString(unwrapped, context.sourceFile);
  const callee = unwrapExpression(value.expression);
  if (!ts.isPropertyAccessExpression(callee)) return;
  const encoder = resolveConstant(callee.expression, context.checker);
  if (!ts.isNewExpression(encoder) || !isUnshadowedGlobal(encoder.expression, 'TextEncoder', context.checker)) return;
  if (mayChangeBeforeUse(unwrapped, context, unwrapped, unwrapped.parent)) return;
  return resolveConstString(value.arguments[0], context.sourceFile);
}

const JWT_MODULES = new Set(['jsonwebtoken', 'jose', '@nestjs/jwt', 'hono/jwt', 'fast-jwt']);
const JWT_CALLEE_NAMES = new Set([
  'jwtVerify',
  'sign',
  'signAsync',
  'verify',
  'verifyAsync',
  'register',
  'forRoot',
  'createSigner',
  'createVerifier',
]);
const FAST_JWT_FACTORIES = new Set(['createSigner', 'createVerifier']);

function canOverrideSecret(prop: ObjectLiteralElementLike): boolean {
  return ts.isSpreadAssignment(prop) || (prop.name !== undefined && ts.isComputedPropertyName(prop.name));
}

interface JwtSecretSite {
  node: Node;
  secretExpr: Expression | undefined;
}

function jwtCallee(call: CallExpression, context: SecurityRuleContext) {
  const name = getCalleeName(call);
  if (!name || (!JWT_CALLEE_NAMES.has(name) && !fileMentions(context.sourceFile, ['hono/jwt']))) return;
  const lib = context.libraryCall(call);
  if (!lib?.module || !JWT_MODULES.has(lib.module)) return;
  const calleeName = lib.module === 'hono/jwt' ? (lib.method ?? lib.exported) : name;
  if (!calleeName || !JWT_CALLEE_NAMES.has(calleeName)) return;
  return { module: lib.module, calleeName, objName: getCalleeObjectName(call) };
}

function jwtKeyArgument(call: CallExpression) {
  const second = unwrapExpr(call.arguments[1]);
  return second && ts.isObjectLiteralExpression(second) ? getProperty(second, 'secret') : call.arguments[1];
}

// The key a JWT signing or verification call uses, or undefined for any other call.
function jwtSecretSite(call: CallExpression, context: SecurityRuleContext): JwtSecretSite | undefined {
  const lib = jwtCallee(call, context);
  if (!lib) return;
  const { calleeName, objName } = lib;

  let secretExpr: Expression | undefined;
  if (lib.module === 'fast-jwt') {
    // fast-jwt takes the key only as `key` in the factory options.
    if (!FAST_JWT_FACTORIES.has(calleeName)) return;
    secretExpr = literalOptionValue(call.arguments[0], 'key');
  } else if (lib.module === '@nestjs/jwt' && objName !== 'JwtModule') {
    // JwtService takes the payload/token first and the key only via options.secret.
    const options = unwrapExpr(call.arguments[1]);
    // A spread or computed key can overwrite `secret`, so the literal is not the effective key.
    if (options && ts.isObjectLiteralExpression(options) && !options.properties.some(canOverrideSecret)) {
      secretExpr = getProperty(options, 'secret');
    }
  } else if (calleeName === 'jwtVerify' || (calleeName === 'sign' && call.arguments.length === 1)) {
    secretExpr = call.arguments[1] ?? call.arguments[0];
  } else if (
    (calleeName === 'sign' || calleeName === 'verify') &&
    // Both libraries take the key second under any import name.
    (objName === 'jwt' || !objName || lib.module === 'jsonwebtoken' || lib.module === 'hono/jwt')
  ) {
    secretExpr = jwtKeyArgument(call);
  } else if (objName === 'JwtModule' && (calleeName === 'register' || calleeName === 'forRoot')) {
    const opts = unwrapExpr(call.arguments[0]);
    if (opts && ts.isObjectLiteralExpression(opts)) secretExpr = getProperty(opts, 'secret');
  } else if (
    (calleeName === 'sign' || calleeName === 'signAsync' || calleeName === 'verify' || calleeName === 'verifyAsync') &&
    objName?.toLowerCase().includes('jwt')
  ) {
    secretExpr = jwtKeyArgument(call);
  } else {
    return;
  }

  return { node: secretExpr ?? call, secretExpr };
}

function checkJwtWeakSecret(call: CallExpression, context: SecurityRuleContext): void {
  const site = jwtSecretSite(call, context);
  if (site) reportWeakJwtSecret(site.node, site.secretExpr, context);
}

function hasWeakJwtSecret(secretExpr: Expression | undefined, context: SecurityRuleContext): boolean {
  const literal = extractEncodedSecret(secretExpr, context);
  return literal !== undefined && isWeakJwtSecret(literal);
}

// `hardcoded-secret` leaves this key to the more specific `jwt-weak-secret-literal`.
export function reportsWeakJwtSecret(call: CallExpression, context: SecurityRuleContext): boolean {
  const site = jwtSecretSite(call, context);
  return site !== undefined && hasWeakJwtSecret(site.secretExpr, context);
}

// `name` in an options object literal that no spread or computed key can override.
function literalOptionValue(argument: Expression | undefined, name: string): Expression | undefined {
  const options = unwrapExpr(argument);
  if (!options || !ts.isObjectLiteralExpression(options) || options.properties.some(canOverrideSecret)) return;
  return getProperty(options, name);
}

function reportWeakJwtSecret(node: Node, secretExpr: Expression | undefined, context: SecurityRuleContext): void {
  if (!hasWeakJwtSecret(secretExpr, context)) return;
  context.report(
    node,
    'jwt-weak-secret-literal',
    'JWT signing/verification uses a short (< 32 chars) or weak literal secret, making tokens vulnerable to offline brute-force forgery. Load a >= 256-bit random secret from environment/KMS.',
  );
}

// passport-jwt `secretOrKey`, in `new Strategy(options)` or a Nest strategy's `super(options)`. With
// `secretOrKeyProvider` the key is looked up at run time instead.
function checkPassportJwtSecret(node: CallExpression | NewExpression, context: SecurityRuleContext): void {
  const argument = passportJwtOptions(node, context);
  if (!argument || literalOptionValue(argument, 'secretOrKeyProvider')) return;
  const secretExpr = literalOptionValue(argument, 'secretOrKey');
  if (secretExpr) reportWeakJwtSecret(secretExpr, secretExpr, context);
}

function hasBatchOrCostLimit(options: ObjectLiteralExpression): boolean {
  const batching = unwrapExpr(getProperty(options, 'batching'));
  if (batching && ts.isObjectLiteralExpression(batching) && getProperty(batching, 'limit')) {
    return true;
  }
  if (getProperty(options, 'maxBatchSize') || getProperty(options, 'batchLimit')) return true;
  const validationRules = getProperty(options, 'validationRules');
  if (validationRules && GRAPHQL_LIMIT_PATTERN.test(validationRules.getText())) return true;
  const plugins = getProperty(options, 'plugins');
  if (plugins && GRAPHQL_LIMIT_PATTERN.test(plugins.getText())) return true;
  return false;
}

function checkGraphqlBatching(node: CallExpression | NewExpression, context: SecurityRuleContext): void {
  const calleeName = getCalleeName(node);
  const objName = getCalleeObjectName(node);
  const isServer =
    (ts.isNewExpression(node) && calleeName === 'ApolloServer') ||
    (ts.isCallExpression(node) && GRAPHQL_FACTORIES.has(calleeName ?? '')) ||
    (ts.isCallExpression(node) &&
      objName === 'GraphQLModule' &&
      (calleeName === 'forRoot' || calleeName === 'forRootAsync'));
  if (!isServer) return;

  const firstArg = unwrapExpr(node.arguments?.[0]);
  if (!firstArg || !ts.isObjectLiteralExpression(firstArg)) return;

  const allowBatch = getProperty(firstArg, 'allowBatchedHttpRequests');
  const batching = getProperty(firstArg, 'batching');
  const batchEnabled = isBooleanLiteral(allowBatch, true) || isBooleanLiteral(batching, true);
  if (!batchEnabled || hasBatchOrCostLimit(firstArg)) return;

  context.report(
    node,
    'graphql-batching-unbounded',
    'GraphQL batching is enabled without a batch size, query depth, or cost/complexity limit, allowing batching DoS and brute-force attacks.',
  );
}

export const checks: Readonly<Record<string, readonly SecurityCheck[]>> = {
  SourceFile: [
    (node, context) => {
      if (!ts.isSourceFile(node)) return;
      checkServerActions(node, context);
      checkRouteActions(node, context);
      checkExpressCookieAuthCsrf(node, context);
      checkFrameworkCookieAuthCsrf(node, context);
    },
  ],
  CallExpression: [
    (node, context) => {
      if (!ts.isCallExpression(node)) return;
      checkSsrfRedirectCall(node, context);
      checkVmCall(node, context);
      checkUnsafeEvalLibraryCall(node, context);
      checkJwtWeakSecret(node, context);
      checkPassportJwtSecret(node, context);
      checkGraphqlBatching(node, context);
      checkMercuriusBatching(node, context);
    },
  ],
  NewExpression: [
    (node, context) => {
      if (!ts.isNewExpression(node)) return;
      checkVmCall(node, context);
      checkUnsafeEvalLibraryCall(node, context);
      checkPassportJwtSecret(node, context);
      checkGraphqlBatching(node, context);
    },
  ],
};
