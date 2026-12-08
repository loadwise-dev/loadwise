import { constInitializer, importedMember, resolveImportedBinding } from '../../shared/analysis/ast-semantics.js';
import { ts } from '../engine/compiler.js';
import { propertyKey } from './transaction-flow.js';
import type { Expression, Node, SourceFile } from 'typescript';
import type { CheckerAdapter, PerformanceRuleContext, ProgramAdapter } from '../../shared/types.js';

const MONGOOSE_SETTING = 'transactionAsyncLocalStorage';
// Cheap text filters before a file's syntax is walked.
const SETTING_TEXT: Readonly<Record<string, string>> = { Sequelize: 'useCLS', Mongoose: MONGOOSE_SETTING };

const routedPrograms = new WeakMap<ProgramAdapter, Map<string, boolean>>();

function isFalse(node: Expression | undefined, checker: CheckerAdapter): boolean {
  let value = node && ts.skipOuterExpressions(node);
  const seen = new Set<Expression>();
  while (value && ts.isIdentifier(value)) {
    if (seen.has(value)) return false;
    seen.add(value);
    value = constInitializer(value, checker);
  }
  return value?.kind === ts.SyntaxKind.FalseKeyword;
}

// `Sequelize.useCLS(namespace)`.
function enablesSequelizeCls(node: Node, checker: CheckerAdapter): boolean {
  if (!ts.isCallExpression(node) || !node.arguments.length) return false;
  const callee = ts.skipOuterExpressions(node.expression);
  if (!ts.isPropertyAccessExpression(callee) || callee.name.text !== 'useCLS') return false;
  const receiver = ts.skipOuterExpressions(callee.expression);
  const binding = importedMember(receiver, checker) ?? resolveImportedBinding(receiver, checker);
  return (
    binding?.module === 'sequelize' &&
    (binding.exported === 'Sequelize' || binding.exported === 'default' || binding.exported === '*')
  );
}

function enablesMongooseOption(node: Node, checker: CheckerAdapter): boolean {
  if (ts.isShorthandPropertyAssignment(node)) {
    return node.name.text === MONGOOSE_SETTING && !isFalse(node.name, checker);
  }
  return (
    ts.isPropertyAssignment(node) && propertyKey(node.name) === MONGOOSE_SETTING && !isFalse(node.initializer, checker)
  );
}

// Mongoose's singleton setter accepts a setting name or an object of settings.
function enablesMongooseStorage(node: Node, checker: CheckerAdapter): boolean {
  if (!ts.isCallExpression(node) || !node.arguments.length) return false;
  const [setting, value] = node.arguments;
  const key = ts.skipOuterExpressions(setting);
  const enablesSetting = ts.isObjectLiteralExpression(key)
    ? key.properties.some((option) => enablesMongooseOption(option, checker))
    : ts.isStringLiteralLike(key) && key.text === MONGOOSE_SETTING && !!value && !isFalse(value, checker);
  if (!enablesSetting) return false;
  const setter = importedMember(node.expression, checker);
  return setter?.module === 'mongoose' && setter.exported === 'set';
}

const ENABLERS: Readonly<Record<string, (node: Node, checker: CheckerAdapter) => boolean>> = {
  Sequelize: enablesSequelizeCls,
  Mongoose: enablesMongooseStorage,
};

function enablesRouting(file: SourceFile, library: string, checker: CheckerAdapter): boolean {
  const enables = ENABLERS[library];
  if (file.isDeclarationFile || !file.text.includes(SETTING_TEXT[library])) return false;
  return !!(function visit(node: Node): true | undefined {
    return enables(node, checker) || ts.forEachChild(node, visit);
  })(file);
}

/**
 * Whether the project turns on a setting that binds a library's queries to the running transaction
 * without passing it: Sequelize CLS (`useCLS`) or Mongoose `transactionAsyncLocalStorage`. Comments,
 * strings, and settings that resolve to a literal `false` do not count.
 */
function isContextRouted(library: string, context: PerformanceRuleContext, sourceFile: SourceFile): boolean {
  if (!ENABLERS[library]) return false;
  let cache = routedPrograms.get(context.program);
  if (!cache) routedPrograms.set(context.program, (cache = new Map()));
  let routed = cache.get(library);
  if (routed === undefined) {
    // The native engine lists project sources through getToolingSourceFiles only.
    const files = context.program.getToolingSourceFiles?.() ?? context.program.getSourceFiles?.() ?? [];
    routed = files.some((file) => enablesRouting(file, library, context.checker));
    cache.set(library, routed);
  }
  return routed || enablesRouting(sourceFile, library, context.checker);
}

export { isContextRouted };
