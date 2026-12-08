import {
  constInitializer,
  effectiveProperty,
  importedMember,
  resolveImportedBinding,
} from '../../shared/analysis/ast-semantics.js';
import { ts } from '../engine/compiler.js';
import type { Expression, Node, SourceFile } from 'typescript';
import type { CheckerAdapter, PerformanceRuleContext, ProgramAdapter } from '../../shared/types.js';

const MONGOOSE_SETTING = 'transactionAsyncLocalStorage';

const routedPrograms = new WeakMap<ProgramAdapter, Map<string, boolean>>();

type MongooseSetting = 'enabled' | 'disabled' | 'unknown';

function booleanSetting(node: Expression | undefined, checker: CheckerAdapter): MongooseSetting {
  let value = node && ts.skipOuterExpressions(node);
  const seen = new Set<Expression>();
  while (value && ts.isIdentifier(value)) {
    if (seen.has(value)) return 'unknown';
    seen.add(value);
    value = constInitializer(value, checker);
  }
  if (value?.kind === ts.SyntaxKind.TrueKeyword) return 'enabled';
  return value?.kind === ts.SyntaxKind.FalseKeyword ? 'disabled' : 'unknown';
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

// The singleton setter accepts a setting name or an object of settings.
function mongooseSetting(node: Node, checker: CheckerAdapter): MongooseSetting | undefined {
  if (!ts.isCallExpression(node)) return;
  const [setting, value] = node.arguments;
  if (!setting) return;
  const key = ts.skipOuterExpressions(setting);
  let state: MongooseSetting;
  if (ts.isObjectLiteralExpression(key)) {
    const option = effectiveProperty(key, MONGOOSE_SETTING, { guardSpreadGetters: true });
    if (!option) return;
    state =
      option !== 'unknown' && ts.isShorthandPropertyAssignment(option)
        ? booleanSetting(option.name, checker)
        : booleanSetting(
            option !== 'unknown' && ts.isPropertyAssignment(option) ? option.initializer : undefined,
            checker,
          );
  } else {
    if (!ts.isStringLiteralLike(key) || key.text !== MONGOOSE_SETTING || !value) return;
    state = booleanSetting(value, checker);
  }
  const setter = importedMember(node.expression, checker);
  if (setter?.module === 'mongoose' && setter.exported === 'set') return state;
}

function fileMongooseSetting(file: SourceFile, checker: CheckerAdapter): MongooseSetting | undefined {
  if (file.isDeclarationFile || !file.text.includes(MONGOOSE_SETTING)) return;
  let effective: MongooseSetting | undefined;
  let mayDisable = false;
  (function visit(node: Node): void {
    const state = mongooseSetting(node, checker);
    if (state !== undefined) {
      const parent = node.parent;
      if (ts.isExpressionStatement(parent) && parent.parent === file) effective = state;
      else if (state !== 'enabled') mayDisable = true;
    }
    ts.forEachChild(node, visit);
  })(file);
  return mayDisable ? 'unknown' : effective;
}

function enablesSequelizeRouting(file: SourceFile, checker: CheckerAdapter): boolean {
  if (file.isDeclarationFile || !file.text.includes('useCLS')) return false;
  return file.statements.some(
    (statement) =>
      ts.isExpressionStatement(statement) &&
      enablesSequelizeCls(ts.skipOuterExpressions(statement.expression), checker),
  );
}

/** Whether the project's observable settings establish automatic transaction binding. */
function isContextRouted(library: string, context: PerformanceRuleContext, sourceFile: SourceFile): boolean {
  if (library !== 'Mongoose' && library !== 'Sequelize') return false;
  let cache = routedPrograms.get(context.program);
  if (!cache) routedPrograms.set(context.program, (cache = new Map()));
  const cached = cache.get(library);
  if (cached !== undefined) return cached;

  // The native engine lists project sources through getToolingSourceFiles only.
  const programFiles = context.program.getToolingSourceFiles?.() ?? context.program.getSourceFiles?.() ?? [];
  const files = programFiles.includes(sourceFile) ? programFiles : [...programFiles, sourceFile];
  let routed: boolean;
  if (library === 'Mongoose') {
    const settings = files.map((file) => fileMongooseSetting(file, context.checker));
    // Module startup order is unknown when separate files set different values.
    routed = settings.includes('enabled') && !settings.some((state) => state === 'disabled' || state === 'unknown');
  } else {
    routed = files.some((file) => enablesSequelizeRouting(file, context.checker));
  }
  cache.set(library, routed);
  return routed;
}

export { isContextRouted };
