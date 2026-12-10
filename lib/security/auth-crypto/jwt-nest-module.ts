// The NestJS JwtModule registration a provider's module makes: what it proves about expiry, pinned
// verify algorithms and public keys, for JwtService calls on an injected service.
import { ts } from '../../performance/engine/compiler.js';
import { isEffectivelySet } from '../../shared/analysis/ast-semantics.js';
import { importedFrom } from '../bindings.js';
import {
  fileMentions,
  findProperty,
  hasSpread,
  isFunctionExpressionLike,
  libraryFunction,
  resolveConstant,
} from './shared.js';
import type { CallExpression, Expression, Node, ObjectLiteralExpression, PropertyAccessExpression } from 'typescript';
import type { CheckerAdapter, ProgramAdapter, SecurityRuleContext, SymbolAdapter } from '../../shared/types.js';

const nestJwt = '@nestjs/jwt';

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
  if (imports.some((node) => ts.isSpreadElement(node)) || providers.some((node) => ts.isSpreadElement(node))) return;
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
  for (const provider of [...providers, ...controllers].filter((node) => ts.isIdentifier(node))) {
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
export { nestJwt, injectedModuleOptions, optionsArgument, propertyValue };
