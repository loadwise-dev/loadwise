// Phase 5 security rules: Next.js Server Actions, SSRF redirect bypass, VM sandbox escape,
// weak JWT secret literals, unbounded GraphQL batching, and cookie auth without CSRF.
import { ts } from '../performance/engine/compiler.js';
import { typeFromPackage } from '../performance/analysis/package-types.js';
import { reviewedReason, reviewMarkers } from '../performance/analysis/review-context.js';
import { libraryCall } from './bindings.js';
import { checkExpressCookieAuthCsrf } from './cookie-csrf.js';
import { checkFrameworkCookieAuthCsrf } from './cookie-csrf-frameworks.js';
import { checkSsrfRedirectCall } from './redirect-settings.js';
import { createFileContext } from './file-context.js';
import { createTaint } from './taint/index.js';
import { hotPathOf } from '../shared/analysis/hot-path-graph.js';
import {
  resolveImportedBinding,
  resolveRequiredModule,
  staticMemberName,
  unwrapExpression,
} from '../shared/analysis/ast-semantics.js';
import { constantDeclaration } from './request-forgery/shared.js';
import { findLexicalDeclaration } from './lexical-declaration.js';
import { checkMercuriusBatching } from './mercurius-batching.js';
import { checkRouteActions } from './route-action-routes.js';
import { hasVmMemberReplacement } from './vm-module-members.js';
import { checkUnsafeEvalLibraryCall } from './unsafe-eval-libraries.js';
import { passportJwtOptions } from './auth-crypto/jwt-libraries.js';
import { fileMentions } from './auth-crypto/shared.js';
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
import type {
  Finding,
  LibraryCall,
  ProgramAdapter,
  ReportDetails,
  RulePolicy,
  SecurityRuleContext,
  TaintApi,
} from '../shared/types.js';
import type { SecurityCheck } from './types/security-check.js';

type FunctionNode = FunctionDeclaration | FunctionExpression | ArrowFunction;

interface LocatedFinding extends Finding {
  file: string;
  line: number;
  column: number;
}

const AUTH_CALL_PATTERN =
  /^(?:getSession|getServerSession|auth|currentUser|requireAuth|verifySession|getAuth|requireSession|requireUser|authenticate|authorize|validateSession|verifyAuth|ensureAuth|checkAuth|withAuth)$/i;
const AUTH_HOC_PATTERN = /^(?:withAuth|authAction|authenticatedAction|protectedAction)$/i;
const VM_UNSAFE_METHODS = new Set(['runInNewContext', 'runInThisContext', 'runInContext']);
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

function isWrappedInAuthHoc(fn: FunctionNode): boolean {
  const parent = fn.parent;
  if (!parent || !ts.isCallExpression(parent)) return false;
  const name = getCalleeName(parent);
  return Boolean(name && AUTH_HOC_PATTERN.test(name));
}

function checkServerActionNode(fn: FunctionNode, fileUseServer: boolean, context: SecurityRuleContext): void {
  if (!hasAsyncModifier(fn)) return;
  if (isWrappedInAuthHoc(fn)) return;
  const fnUseServer = Boolean(fn.body && ts.isBlock(fn.body) && hasDirective(fn.body.statements, 'use server'));
  if (!fnUseServer && !fileUseServer) return;
  if (!fnUseServer && fileUseServer) {
    const isDirectExport = hasExportModifier(fn);
    const parent = fn.parent;
    const isVarExport =
      parent &&
      ts.isVariableDeclaration(parent) &&
      parent.parent?.parent &&
      ts.isVariableStatement(parent.parent.parent) &&
      hasExportModifier(parent.parent.parent);
    if (!isDirectExport && !isVarExport) return;
  }
  if (fn.body && containsAuthCall(fn.body)) return;
  context.report(
    fn,
    'server-action-missing-auth',
    'Exported Next.js Server Action has no authentication or session verification. Verify the caller session (e.g. `auth()`, `getServerSession()`, or `requireAuth()`) before mutating state.',
  );
}

function checkServerActions(sourceFile: SourceFile, context: SecurityRuleContext): void {
  const fileUseServer = hasDirective(sourceFile.statements, 'use server');
  if (!fileUseServer && !sourceFile.text.includes('use server')) return;
  (function visit(node: Node): void {
    if (ts.isFunctionDeclaration(node) || ts.isFunctionExpression(node) || ts.isArrowFunction(node)) {
      checkServerActionNode(node, fileUseServer, context);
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
  if (!member || !(member === 'Script' || VM2_CLASSES.has(member) || VM_UNSAFE_METHODS.has(member))) return;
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
  if (ts.isNewExpression(node) ? calleeName !== 'Script' : !VM_UNSAFE_METHODS.has(calleeName)) return;

  const codeArg = node.arguments?.[0];
  const contextArg =
    calleeName === 'runInNewContext' || calleeName === 'runInContext' ? node.arguments?.[1] : undefined;
  const code = unwrapExpr(codeArg);
  const initializer =
    code && ts.isIdentifier(code) ? constantDeclaration(code, context.checker)?.initializer : undefined;
  const trace =
    (codeArg && context.taint.trace(codeArg, 'code')) ?? (contextArg && context.taint.trace(contextArg, 'code'));
  if (!trace && (isStaticStringLike(code) || isStaticStringLike(initializer))) return;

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

function extractEncodedSecret(expr: Expression | undefined, sourceFile: SourceFile): string | undefined {
  const unwrapped = unwrapExpr(expr);
  if (!unwrapped) return undefined;
  if (ts.isCallExpression(unwrapped) && getCalleeName(unwrapped) === 'encode' && unwrapped.arguments.length > 0) {
    return resolveConstString(unwrapped.arguments[0], sourceFile);
  }
  return resolveConstString(unwrapped, sourceFile);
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

function checkJwtWeakSecret(call: CallExpression, context: SecurityRuleContext): void {
  const calleeName = getCalleeName(call);
  if (!calleeName || !JWT_CALLEE_NAMES.has(calleeName)) return;
  const lib = context.libraryCall(call);
  if (!lib?.module || !JWT_MODULES.has(lib.module)) return;
  const objName = getCalleeObjectName(call);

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
  } else if ((calleeName === 'sign' || calleeName === 'verify') && (objName === 'jwt' || !objName)) {
    const second = unwrapExpr(call.arguments[1]);
    if (second && ts.isObjectLiteralExpression(second)) {
      secretExpr = getProperty(second, 'secret');
    } else {
      secretExpr = call.arguments[1];
    }
  } else if (objName === 'JwtModule' && (calleeName === 'register' || calleeName === 'forRoot')) {
    const opts = unwrapExpr(call.arguments[0]);
    if (opts && ts.isObjectLiteralExpression(opts)) secretExpr = getProperty(opts, 'secret');
  } else if (
    (calleeName === 'sign' || calleeName === 'signAsync' || calleeName === 'verify' || calleeName === 'verifyAsync') &&
    objName?.toLowerCase().includes('jwt')
  ) {
    const second = unwrapExpr(call.arguments[1]);
    if (second && ts.isObjectLiteralExpression(second)) {
      secretExpr = getProperty(second, 'secret');
    } else {
      secretExpr = call.arguments[1];
    }
  } else {
    return;
  }

  reportWeakJwtSecret(secretExpr ?? call, secretExpr, context);
}

// `name` in an options object literal that no spread or computed key can override.
function literalOptionValue(argument: Expression | undefined, name: string): Expression | undefined {
  const options = unwrapExpr(argument);
  if (!options || !ts.isObjectLiteralExpression(options) || options.properties.some(canOverrideSecret)) return;
  return getProperty(options, name);
}

function reportWeakJwtSecret(node: Node, secretExpr: Expression | undefined, context: SecurityRuleContext): void {
  const literal = extractEncodedSecret(secretExpr, context.sourceFile);
  if (literal === undefined || !isWeakJwtSecret(literal)) return;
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

// Exported for tests: runs only these checks on one file. The scanner reaches them through `checks`.
export function collectPhase5SecurityFindings(
  program: ProgramAdapter,
  sourceFile: SourceFile,
  policy?: RulePolicy,
): LocatedFinding[] {
  const checker = program.getTypeChecker();
  const findings: LocatedFinding[] = [];
  const reported = new Set<string>();
  const hasReviewComments = reviewMarkers.some((marker) => sourceFile.text.includes(marker));
  const fileContext = createFileContext(sourceFile);
  let taint: TaintApi | undefined;
  const libraryCalls = new WeakMap<CallExpression | NewExpression, LibraryCall | undefined>();

  const context: SecurityRuleContext = {
    program,
    checker,
    sourceFile,
    policy,
    fileContext,
    strictNullChecks: policy
      ? Boolean(program.getCompilerOptions().strictNullChecks ?? program.getCompilerOptions().strict)
      : false,
    isPackageType: (node: Node, packages: readonly string[], typeNames?: readonly string[]) =>
      typeFromPackage(checker.getTypeAtLocation(node), packages, typeNames),
    libraryCall(call: CallExpression | NewExpression) {
      if (!libraryCalls.has(call)) libraryCalls.set(call, libraryCall(call, context));
      return libraryCalls.get(call);
    },
    get taint() {
      return (taint ??= createTaint(program));
    },
    report(node: Node, ruleId: string, message: string, contextualReason?: string, details?: ReportDetails) {
      const start = node.getStart(sourceFile);
      const key = `${start}:${ruleId}`;
      if (reported.has(key)) return;
      reported.add(key);
      const { line, character } = sourceFile.getLineAndCharacterOfPosition(start);
      const reason =
        (hasReviewComments && reviewedReason(sourceFile, line, ruleId)) ||
        contextualReason ||
        fileContext.testSourceReason;
      const finding: LocatedFinding = {
        file: sourceFile.fileName,
        line: line + 1,
        column: character + 1,
        ruleId,
        message,
      };
      if (reason) finding.contextualReason = reason;
      const { taint: traced, ...rest }: ReportDetails = details ?? {};
      Object.assign(finding, rest);
      if (traced) finding.trace = traced.steps;
      finding.hotPath = hotPathOf(node, program);
      findings.push(finding);
    },
  };

  (function visit(node: Node): void {
    const kindName = ts.SyntaxKind[node.kind];
    const kindChecks = kindName ? checks[kindName] : undefined;
    if (kindChecks) for (const check of kindChecks) check(node, context);
    ts.forEachChild(node, visit);
  })(sourceFile);

  return findings.sort(
    (left, right) => left.line - right.line || left.column - right.column || left.ruleId.localeCompare(right.ruleId),
  );
}
