// Which Node server framework a call starts: `app.listen()` on an Express, NestJS, Fastify or Koa
// app, or `serve()` from @hono/node-server. Shared by express-missing-helmet and
// express-missing-compression, which both report the server start when the project registers no
// middleware for it.
import { ts } from '../../shared/analysis/compiler.js';
import { declaredInPackage } from '../schema/ts-helpers.js';
import { importedFrom } from '../../security/bindings.js';
import type { CallExpression, Expression, NewExpression, SourceFile } from 'typescript';
import type { CheckerAdapter } from '../../shared/types.js';

type ServerFramework = 'express' | 'nest' | 'nest-fastify' | 'fastify' | 'koa' | 'hono';

const EXPRESS_PACKAGES = ['express', '@types/express', '@types/express-serve-static-core'];
const NEST_PACKAGES = ['@nestjs/common', '@nestjs/core'];
const FASTIFY_PACKAGES = ['fastify'];
const KOA_PACKAGES = ['koa', '@types/koa'];

const moduleImportPatterns = new Map<string, RegExp>();
const moduleImportCache = new WeakMap<SourceFile, Map<string, boolean>>();

function importsModule(sourceFile: SourceFile, moduleName: string): boolean {
  let byModule = moduleImportCache.get(sourceFile);
  if (byModule) {
    const cached = byModule.get(moduleName);
    if (cached !== undefined) return cached;
  } else {
    byModule = new Map();
    moduleImportCache.set(sourceFile, byModule);
  }
  let pattern = moduleImportPatterns.get(moduleName);
  if (!pattern) {
    const escaped = moduleName.replaceAll(/[.*+?^${}()|[\]\\]/g, '\\$&');
    pattern = new RegExp(`['"]${escaped}(?:/[^'"]*)?['"]`);
    moduleImportPatterns.set(moduleName, pattern);
  }
  const imported = pattern.test(sourceFile.text);
  byModule.set(moduleName, imported);
  return imported;
}

// The call or `new` expression a `const app = ...` receiver is initialized with, past `await`.
function appInitializer(receiver: Expression, checker: CheckerAdapter): CallExpression | NewExpression | undefined {
  if (!ts.isIdentifier(receiver)) return;
  const declaration = checker.getSymbolAtLocation(receiver)?.valueDeclaration;
  if (!declaration || !ts.isVariableDeclaration(declaration) || !declaration.initializer) return;
  let value = ts.skipOuterExpressions(declaration.initializer);
  while (ts.isAwaitExpression(value)) value = ts.skipOuterExpressions(value.expression);
  return ts.isCallExpression(value) || ts.isNewExpression(value) ? value : undefined;
}

// `const app = express()` when express has no types: the receiver itself must be the app, so
// `io.listen()` or a second server in the same file is not mistaken for it.
function initializedByExpressCall(receiver: Expression, checker: CheckerAdapter) {
  const call = appInitializer(receiver, checker);
  return !!call && ts.isCallExpression(call) && ts.isIdentifier(call.expression) && call.expression.text === 'express';
}

// The `NestFactory` method a `const app = await NestFactory.create(AppModule)` receiver comes from.
function nestFactoryMethod(receiver: Expression, checker: CheckerAdapter) {
  const call = appInitializer(receiver, checker);
  const callee = call && ts.isCallExpression(call) && ts.isPropertyAccessExpression(call.expression) && call.expression;
  return callee && ts.isIdentifier(callee.expression) && callee.expression.text === 'NestFactory'
    ? callee.name.text
    : undefined;
}

// Only `NestFactory.create()` serves HTTP; a `createMicroservice()` app listens on a transport such
// as Redis or gRPC and sends no HTTP responses.
function isNestHttpListen(callee: Expression, receiver: Expression, checker: CheckerAdapter) {
  const method = nestFactoryMethod(receiver, checker);
  if (method !== undefined) return method === 'create';
  return declaredInPackage(callee, checker, NEST_PACKAGES);
}

function isRequireOf(expression: Expression, moduleName: string) {
  const call = ts.skipOuterExpressions(expression);
  if (!ts.isCallExpression(call) || !ts.isIdentifier(call.expression) || call.expression.text !== 'require')
    return false;
  const [specifier] = call.arguments;
  return !!specifier && ts.isStringLiteralLike(specifier) && specifier.text === moduleName;
}

// `Fastify()`, `new Koa()` or `require('fastify')({ logger: true })` with the factory bound to the
// package, so a project function that shares the name is not mistaken for it.
function initializedByPackageFactory(receiver: Expression, checker: CheckerAdapter, moduleName: string) {
  const factory = appInitializer(receiver, checker)?.expression;
  if (!factory) return false;
  if (isRequireOf(factory, moduleName)) return true;
  return ts.isIdentifier(factory) && importedFrom(factory, checker)?.module === moduleName;
}

function listenedFramework(call: CallExpression, checker: CheckerAdapter): ServerFramework | undefined {
  const callee = ts.skipOuterExpressions(call.expression);
  if (!ts.isPropertyAccessExpression(callee) || callee.name.text !== 'listen') return;
  const sourceFile = call.getSourceFile();
  const receiver = ts.skipOuterExpressions(callee.expression);
  if (
    importsModule(sourceFile, 'express') &&
    (declaredInPackage(callee, checker, EXPRESS_PACKAGES) || initializedByExpressCall(receiver, checker))
  )
    return 'express';
  if (importsModule(sourceFile, '@nestjs/core') && isNestHttpListen(callee, receiver, checker))
    return importsModule(sourceFile, '@nestjs/platform-fastify') ? 'nest-fastify' : 'nest';
  if (
    importsModule(sourceFile, 'fastify') &&
    (declaredInPackage(callee, checker, FASTIFY_PACKAGES) || initializedByPackageFactory(receiver, checker, 'fastify'))
  )
    return 'fastify';
  if (
    importsModule(sourceFile, 'koa') &&
    (declaredInPackage(callee, checker, KOA_PACKAGES) || initializedByPackageFactory(receiver, checker, 'koa'))
  )
    return 'koa';
}

// Hono on Node starts through `serve()`; on Workers, Bun and Deno the runtime serves the app, which
// has no start call to report.
function isHonoNodeServe(call: CallExpression, checker: CheckerAdapter) {
  const callee = ts.skipOuterExpressions(call.expression);
  if (!ts.isIdentifier(callee)) return false;
  const binding = importedFrom(callee, checker);
  return binding?.module === '@hono/node-server' && binding.exported === 'serve';
}

function startedServerFramework(call: CallExpression, checker: CheckerAdapter): ServerFramework | undefined {
  if (isHonoNodeServe(call, checker)) return 'hono';
  return listenedFramework(call, checker);
}

export { importsModule, startedServerFramework };
export type { ServerFramework };
