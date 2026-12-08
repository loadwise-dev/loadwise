import { ts } from '../engine/compiler.js';
import { propertyKey } from './transaction-flow.js';
import type { Node, SourceFile } from 'typescript';
import type { PerformanceRuleContext, ProgramAdapter } from '../../shared/types.js';

const MONGOOSE_SETTING = 'transactionAsyncLocalStorage';
// Cheap text filters before a file's syntax is walked.
const SETTING_TEXT: Readonly<Record<string, string>> = { Sequelize: 'useCLS', Mongoose: MONGOOSE_SETTING };

const routedPrograms = new WeakMap<ProgramAdapter, Map<string, boolean>>();

function isFalse(node: Node | undefined): boolean {
  return !!node && ts.skipOuterExpressions(node).kind === ts.SyntaxKind.FalseKeyword;
}

// `Sequelize.useCLS(namespace)`.
function enablesSequelizeCls(node: Node): boolean {
  if (!ts.isCallExpression(node) || !node.arguments.length) return false;
  const callee = ts.skipOuterExpressions(node.expression);
  const name = ts.isPropertyAccessExpression(callee) ? callee.name.text : ts.isIdentifier(callee) ? callee.text : '';
  return name === 'useCLS';
}

// `mongoose.set('transactionAsyncLocalStorage', on)` or `{ transactionAsyncLocalStorage: on }`, with
// any value but a literal `false`.
function enablesMongooseStorage(node: Node): boolean {
  if (ts.isCallExpression(node)) {
    const [key, value] = node.arguments;
    return !!key && ts.isStringLiteralLike(key) && key.text === MONGOOSE_SETTING && !!value && !isFalse(value);
  }
  if (ts.isShorthandPropertyAssignment(node)) return node.name.text === MONGOOSE_SETTING;
  return ts.isPropertyAssignment(node) && propertyKey(node.name) === MONGOOSE_SETTING && !isFalse(node.initializer);
}

const ENABLERS: Readonly<Record<string, (node: Node) => boolean>> = {
  Sequelize: enablesSequelizeCls,
  Mongoose: enablesMongooseStorage,
};

function enablesRouting(file: SourceFile, library: string): boolean {
  const enables = ENABLERS[library];
  if (file.isDeclarationFile || !file.text.includes(SETTING_TEXT[library])) return false;
  return !!(function visit(node: Node): true | undefined {
    return enables(node) || ts.forEachChild(node, visit);
  })(file);
}

/**
 * Whether the project turns on a setting that binds a library's queries to the running transaction
 * without passing it: Sequelize CLS (`useCLS`) or Mongoose `transactionAsyncLocalStorage`. Comments,
 * strings and a literal `false` do not count.
 */
function isContextRouted(library: string, context: PerformanceRuleContext, sourceFile: SourceFile): boolean {
  if (!ENABLERS[library]) return false;
  let cache = routedPrograms.get(context.program);
  if (!cache) routedPrograms.set(context.program, (cache = new Map()));
  let routed = cache.get(library);
  if (routed === undefined) {
    // The native engine lists project sources through getToolingSourceFiles only.
    const files = context.program.getToolingSourceFiles?.() ?? context.program.getSourceFiles?.() ?? [];
    routed = files.some((file) => enablesRouting(file, library));
    cache.set(library, routed);
  }
  return routed || enablesRouting(sourceFile, library);
}

export { isContextRouted };
