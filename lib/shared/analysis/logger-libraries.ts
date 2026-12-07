// Calls on a logging library's logger, recognised by where the called method is declared rather
// than by what the receiver is named, so `this.pino.error(...)` and `appLog.info(...)` count too.
import { ts } from '../../performance/engine/compiler.js';
import { normalizeSlashes } from '../system/posix-path.js';
import { packageNameOf } from '../system/text-helpers.js';
import { resolveImportedBinding, staticPropertyName, unwrapExpression } from './ast-semantics.js';
import type { Expression, Node, PropertyAccessExpression } from 'typescript';
import type { CheckerAdapter } from '../types.js';

const nodeModulesMarker = '/node_modules/';
const typesScope = '@types/';
const loggerPackages = new Set([
  '@nestjs/common',
  'bunyan',
  'consola',
  'log4js',
  'loglevel',
  'nestjs-pino',
  'pino',
  'signale',
  'winston',
]);
// @nestjs/common declares far more than its logger, so only methods of its logger classes count.
const nestLoggerOwner = /Logger(?:Service)?$/;
// Without type declarations, only module objects that are themselves ready loggers are known:
// `winston.info(...)`, `consola.warn(...)`, `log.error(...)` from loglevel, the static Nest `Logger`.
const readyLoggerExports = new Map<string, readonly string[]>([
  ['@nestjs/common', ['Logger']],
  ['consola', ['default', '*', 'consola']],
  ['loglevel', ['default', '*']],
  ['signale', ['default', '*']],
  ['winston', ['default', '*']],
]);

function declaringPackage(declaration: Node): string | undefined {
  const fileName = normalizeSlashes(declaration.getSourceFile().fileName);
  const start = fileName.lastIndexOf(nodeModulesMarker);
  if (start < 0) return;
  const name = packageNameOf(fileName.slice(start + nodeModulesMarker.length));
  // `@types/bunyan` describes `bunyan`.
  return name.startsWith(typesScope) ? name.slice(typesScope.length) : name;
}

function loggerPackageOf(declaration: Node): string | undefined {
  const packageName = declaringPackage(declaration);
  if (!packageName || !loggerPackages.has(packageName)) return;
  if (packageName !== '@nestjs/common') return packageName;
  const owner = declaration.parent;
  const isLoggerOwner =
    (ts.isClassDeclaration(owner) || ts.isInterfaceDeclaration(owner)) &&
    owner.name !== undefined &&
    nestLoggerOwner.test(owner.name.text);
  return isLoggerOwner ? packageName : undefined;
}

// The logging package that declares the method `access` calls, when every declaration agrees.
function loggerLibraryOf(access: PropertyAccessExpression, checker: CheckerAdapter): string | undefined {
  const declarations = checker.getSymbolAtLocation(access.name)?.declarations ?? [];
  if (declarations.length) {
    const packages = new Set(declarations.map(loggerPackageOf));
    const [only] = packages;
    return packages.size === 1 ? only : undefined;
  }
  const binding = resolveImportedBinding(unwrapExpression(access.expression), checker);
  if (binding?.exported === undefined || !readyLoggerExports.get(binding.module)?.includes(binding.exported)) return;
  return binding.module;
}

// Whether the logger `receiver` names was created, in a variable or property initializer, by a
// call whose options may set `option`: the option itself, a spread, or options that are not an
// object literal and so cannot be read. A logger whose creation is not visible gives false.
function createdWithOption(receiver: Expression, option: string, checker: CheckerAdapter): boolean {
  const logger = unwrapExpression(receiver);
  const name = ts.isIdentifier(logger) ? logger : ts.isPropertyAccessExpression(logger) ? logger.name : undefined;
  const declaration = name && checker.getSymbolAtLocation(name)?.valueDeclaration;
  if (
    !declaration ||
    !(ts.isVariableDeclaration(declaration) || ts.isPropertyDeclaration(declaration)) ||
    !declaration.initializer
  )
    return false;
  const created = unwrapExpression(declaration.initializer);
  if (!ts.isCallExpression(created)) return false;
  return created.arguments.some((argument) => {
    const options = unwrapExpression(argument);
    if (!ts.isObjectLiteralExpression(options)) return true;
    return options.properties.some(
      (property) => ts.isSpreadAssignment(property) || staticPropertyName(property.name) === option,
    );
  });
}

export { createdWithOption, loggerLibraryOf };
