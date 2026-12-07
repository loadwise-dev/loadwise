import { calleeName } from '../../performance/analysis/call-syntax.js';
import { ts } from '../../performance/engine/compiler.js';
import { isUnshadowedGlobal } from '../../shared/analysis/ast-semantics.js';
import { fastJwtFactoryCall } from './jwt-libraries.js';
import { fileMentions, libraryInfo } from './shared.js';
import type {
  CallExpression,
  Expression,
  IfStatement,
  Node,
  PropertyAccessExpression,
  SourceFile,
  Statement,
} from 'typescript';
import type { CheckerAdapter, SecurityRuleContext } from '../../shared/types.js';

const verifyNames = new Set(['verify', 'verifyAsync', 'jwtVerify']);
const clientFrameworkModules = new Set([
  'react',
  'react-dom',
  'preact',
  'vue',
  'svelte',
  'solid-js',
  'lit',
  '@angular/core',
  '@angular/common',
  '@angular/router',
  '@remix-run/react',
  'next/navigation',
  'next/router',
]);
const browserGlobals = ['localStorage', 'sessionStorage', 'window', 'document'];

function isWithin(node: Node, container: Node): boolean {
  return container.pos <= node.pos && node.end <= container.end;
}

function isVerifyCall(node: CallExpression, context: SecurityRuleContext): boolean {
  if (verifyNames.has(calleeName(node) ?? '')) return true;
  if (fastJwtFactoryCall(node.expression, 'createVerifier', context)) return true;
  const info = libraryInfo(node, context);
  if (!info?.module) return false;
  if (info.module !== 'jsonwebtoken' && info.module !== '@nestjs/jwt') return false;
  const name = info.method ?? info.exported;
  return name === 'verify' || name === 'verifyAsync';
}

// Whether the token is verified in `scope` before `until`, a source position, without descending
// into nested functions.
function isVerifiedInside(scope: Node, tokenText: string, until: number, context: SecurityRuleContext): boolean {
  let verified = false;
  (function visit(node: Node): void {
    if (verified) return;
    if (node !== scope && ts.isFunctionLike(node)) return;
    if (
      ts.isCallExpression(node) &&
      node.end <= until &&
      isVerifyCall(node, context) &&
      node.arguments[0]?.getText() === tokenText
    )
      verified = true;
    ts.forEachChild(node, visit);
  })(scope);
  return verified;
}

function isClientSideFile(sourceFile: SourceFile, checker: CheckerAdapter): boolean {
  const first = sourceFile.statements[0];
  if (
    first &&
    ts.isExpressionStatement(first) &&
    ts.isStringLiteralLike(first.expression) &&
    first.expression.text === 'use client'
  )
    return true;
  for (const statement of sourceFile.statements) {
    if (
      ts.isImportDeclaration(statement) &&
      ts.isStringLiteralLike(statement.moduleSpecifier) &&
      clientFrameworkModules.has(statement.moduleSpecifier.text)
    )
      return true;
  }
  if (!fileMentions(sourceFile, browserGlobals)) return false;
  let found = false;
  (function visit(node: Node): void {
    if (found) return;
    if (ts.isIdentifier(node) && browserGlobals.some((name) => isUnshadowedGlobal(node, name, checker))) {
      found = true;
      return;
    }
    ts.forEachChild(node, visit);
  })(sourceFile);
  return found;
}

function isRejectionReturnValue(expression: Expression | undefined): boolean {
  if (!expression) return true;
  let inner = ts.skipOuterExpressions(expression);
  if (
    inner.kind === ts.SyntaxKind.FalseKeyword ||
    inner.kind === ts.SyntaxKind.NullKeyword ||
    (ts.isIdentifier(inner) && inner.text === 'undefined')
  )
    return true;
  while (ts.isCallExpression(inner)) {
    const name = calleeName(inner);
    if (name === 'sendStatus' || name === 'status') return true;
    if (!ts.isPropertyAccessExpression(inner.expression)) break;
    inner = ts.skipOuterExpressions(inner.expression.expression);
  }
  return false;
}

function isRejectionOnlyBranch(branch: Statement): boolean {
  let rejectsOnly = true;
  (function visit(node: Node): void {
    if (!rejectsOnly) return;
    if (ts.isFunctionLike(node)) return;
    if (ts.isReturnStatement(node) && !isRejectionReturnValue(node.expression)) {
      rejectsOnly = false;
      return;
    }
    if (ts.isCallExpression(node) && calleeName(node) === 'next') {
      rejectsOnly = false;
      return;
    }
    ts.forEachChild(node, visit);
  })(branch);
  return rejectsOnly;
}

function isRejectionOnlyIf(statement: IfStatement): boolean {
  if (!isRejectionOnlyBranch(statement.thenStatement)) return false;
  return !statement.elseStatement || isRejectionOnlyBranch(statement.elseStatement);
}

function scanSubsequentStatements(
  statements: readonly Statement[],
  current: Statement,
  tokenText: string,
  context: SecurityRuleContext,
): 'verified' | 'terminated' | 'continue' {
  const index = statements.indexOf(current);
  if (index === -1) return 'terminated';
  for (let i = index + 1; i < statements.length; i++) {
    const stmt = statements[i];
    if (isVerifiedInside(stmt, tokenText, stmt.end, context)) return 'verified';
    if (ts.isReturnStatement(stmt) || ts.isThrowStatement(stmt)) return 'terminated';
  }
  return 'continue';
}

function isVerifiedForClaim(
  claim: PropertyAccessExpression,
  scope: Node,
  tokenText: string,
  isClientJwtDecode: boolean,
  context: SecurityRuleContext,
): boolean {
  if (isClientJwtDecode) return true;
  if (isVerifiedInside(scope, tokenText, claim.getStart(), context)) return true;
  let current: Node | undefined = claim;
  while (current && current !== scope) {
    if (ts.isReturnStatement(current) || ts.isArrowFunction(current)) return false;
    const parent: Node | undefined = current.parent;
    if (!parent || !(ts.isBlock(parent) || ts.isSourceFile(parent) || ts.isCaseClause(parent))) {
      current = parent;
      continue;
    }
    if (ts.isIfStatement(current) && isWithin(claim, current.expression) && !isRejectionOnlyIf(current)) return false;
    if (!ts.isStatement(current)) return false;
    const outcome = scanSubsequentStatements(parent.statements, current, tokenText, context);
    if (outcome === 'verified') return true;
    if (outcome === 'terminated') return false;
    current = parent;
  }
  return false;
}

export { isClientSideFile, isVerifiedForClaim, isVerifiedInside, isWithin };
