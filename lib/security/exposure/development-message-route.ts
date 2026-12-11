import { ts } from '../../performance/engine/compiler.js';
import { hasBitMask } from '../../shared/analysis/ast-helpers.js';
import {
  effectiveProperty,
  importedMember,
  isUnshadowedGlobal,
  memberAccess,
  referencesOf,
  unwrapExpression,
} from '../../shared/analysis/ast-semantics.js';
import { normalizeSlashes } from '../../shared/system/posix-path.js';
import type { CheckerAdapter, ProgramAdapter, SecurityRuleContext } from '../../shared/types.js';
import type {
  Expression,
  FunctionDeclaration,
  Node,
  ObjectLiteralExpression,
  SourceFile,
  SyntaxKind,
} from 'typescript';

const flatRouteFile = /^(.*)\/app\/routes\/(?:[^./][^/]*\/)*[^./][^/]*\.[jt]sx$/;
const developmentRouteReason =
  'The registered route loader rejects non-development requests. Bound diagnostic state and verify the sender.';
const verifiedApplications = new WeakMap<ProgramAdapter, Map<string, boolean>>();
const importedModules = new WeakMap<ProgramAdapter, WeakSet<SourceFile>>();

function hasExportModifier(node: Node, modifier: SyntaxKind.ExportKeyword | SyntaxKind.DefaultKeyword) {
  return ts.canHaveModifiers(node) && (ts.getModifiers(node)?.some((entry) => entry.kind === modifier) ?? false);
}

function rejectsOutsideDevelopment(file: SourceFile, checker: CheckerAdapter): boolean {
  if (!file.text.includes('loader') || file.text.includes('clientLoader')) return false;
  return file.statements.some((statement) => {
    if (!ts.isVariableStatement(statement) || !hasExportModifier(statement, ts.SyntaxKind.ExportKeyword)) return false;
    if (!hasBitMask(statement.declarationList.flags, ts.NodeFlags.Const, ts.NodeFlags.Const)) return false;
    return statement.declarationList.declarations.some((declaration) => {
      if (!ts.isIdentifier(declaration.name) || declaration.name.text !== 'loader' || !declaration.initializer)
        return false;
      const loader = unwrapExpression(declaration.initializer);
      if (!ts.isArrowFunction(loader) || !ts.isBlock(loader.body) || loader.body.statements.length !== 1) return false;
      const [guard] = loader.body.statements;
      if (!ts.isIfStatement(guard)) return false;
      const condition = unwrapExpression(guard.expression);
      if (
        !ts.isBinaryExpression(condition) ||
        condition.operatorToken.kind !== ts.SyntaxKind.ExclamationEqualsEqualsToken
      )
        return false;
      const target = unwrapExpression(condition.right);
      if (!ts.isStringLiteralLike(target) || target.text !== 'development') return false;
      const mode = memberAccess(unwrapExpression(condition.left));
      if (mode?.name !== 'NODE_ENV') return false;
      const environment = memberAccess(unwrapExpression(mode.receiver));
      if (
        environment?.name !== 'env' ||
        !isUnshadowedGlobal(unwrapExpression(environment.receiver), 'process', checker)
      )
        return false;
      const branch = guard.thenStatement;
      return (
        ts.isThrowStatement(branch) ||
        (ts.isBlock(branch) && branch.statements.length === 1 && ts.isThrowStatement(branch.statements[0]))
      );
    });
  });
}

function defaultValue(file: SourceFile | undefined): Expression | undefined {
  const declaration = file?.statements.find(ts.isExportAssignment);
  return declaration && !declaration.isExportEquals ? unwrapExpression(declaration.expression) : undefined;
}

function literalOption(options: ObjectLiteralExpression, name: string): Expression | undefined {
  const property = effectiveProperty(options, name);
  return property && property !== 'unknown' && ts.isPropertyAssignment(property)
    ? unwrapExpression(property.initializer)
    : undefined;
}

function isSsrApplication(config: Expression | undefined): boolean {
  if (!config || !ts.isObjectLiteralExpression(config)) return false;
  const directory = literalOption(config, 'appDirectory');
  if (!directory || !ts.isStringLiteralLike(directory) || directory.text !== 'app') return false;
  return literalOption(config, 'ssr')?.kind === ts.SyntaxKind.TrueKeyword;
}

function includesRouteFiles(options: Expression | undefined): boolean {
  if (!options) return true;
  if (!ts.isObjectLiteralExpression(options)) return false;
  if (options.properties.length === 0) return true;
  if (options.properties.length !== 1) return false;
  const ignores = literalOption(options, 'ignoredRouteFiles');
  const item =
    ignores && ts.isArrayLiteralExpression(ignores) && ignores.elements.length === 1 ? ignores.elements[0] : undefined;
  return !!item && ts.isStringLiteralLike(item) && item.text === '**/.*';
}

// React Router's Remix adapter delegates route registration to flatRoutes for this exact directory.
function registersFlatRoutes(config: Expression | undefined, checker: CheckerAdapter): boolean {
  if (!config || !ts.isCallExpression(config) || config.arguments.length !== 1) return false;
  const adapter = importedMember(config.expression, checker);
  if (
    adapter?.module !== '@react-router/remix-routes-option-adapter' ||
    adapter.exported !== 'remixRoutesOptionAdapter'
  )
    return false;
  const callback = unwrapExpression(config.arguments[0]);
  if (!ts.isArrowFunction(callback) || callback.parameters.length !== 1) return false;
  const body = callback.body;
  const statement = ts.isBlock(body) && body.statements.length === 1 ? body.statements[0] : undefined;
  const result = statement && ts.isReturnStatement(statement) ? statement.expression : body;
  if (!result || !ts.isCallExpression(result) || result.arguments.length < 2 || result.arguments.length > 3)
    return false;
  const binding = importedMember(result.expression, checker);
  if (binding?.module !== 'remix-flat-routes' || binding.exported !== 'flatRoutes') return false;
  const [routeDirectory, registrar, options] = result.arguments;
  const directory = unwrapExpression(routeDirectory);
  return (
    ts.isStringLiteralLike(directory) &&
    directory.text === 'routes' &&
    checker.getSymbolAtLocation(unwrapExpression(registrar))?.valueDeclaration === callback.parameters[0] &&
    includesRouteFiles(unwrapExpression(options))
  );
}

function hasFlatRouteRegistration(application: string, context: SecurityRuleContext): boolean {
  const { program, checker } = context;
  let cache = verifiedApplications.get(program);
  if (!cache) verifiedApplications.set(program, (cache = new Map()));
  const known = cache.get(application);
  if (known !== undefined) return known;
  const files = program.getSourceFiles?.() ?? program.getToolingSourceFiles?.() ?? [];
  const config = files.find((file) => normalizeSlashes(file.fileName) === `${application}/react-router.config.ts`);
  const routes = files.find((file) => normalizeSlashes(file.fileName) === `${application}/app/routes.ts`);
  const registered = isSsrApplication(defaultValue(config)) && registersFlatRoutes(defaultValue(routes), checker);
  cache.set(application, registered);
  return registered;
}

function projectImports(program: ProgramAdapter, checker: CheckerAdapter): WeakSet<SourceFile> | undefined {
  const cached = importedModules.get(program);
  if (cached) return cached;
  const files = program.getSourceFiles?.() ?? program.getToolingSourceFiles?.();
  if (!files) return;
  const targets = new WeakSet<SourceFile>();
  function add(specifier: Node | undefined) {
    if (!specifier || !ts.isStringLiteralLike(specifier)) return;
    const target = checker.getSymbolAtLocation(specifier)?.declarations?.find(ts.isSourceFile);
    if (target) targets.add(target);
  }
  function collectCalls(node: Node) {
    if (
      ts.isCallExpression(node) &&
      (node.expression.kind === ts.SyntaxKind.ImportKeyword || isUnshadowedGlobal(node.expression, 'require', checker))
    )
      add(node.arguments[0]);
    ts.forEachChild(node, collectCalls);
  }
  for (const source of files) {
    if (source.isDeclarationFile) continue;
    for (const statement of source.statements) {
      if (ts.isImportDeclaration(statement) && !statement.importClause?.isTypeOnly) add(statement.moduleSpecifier);
      if (ts.isExportDeclaration(statement) && !statement.isTypeOnly) add(statement.moduleSpecifier);
    }
    if (/\b(?:import|require)\s*\(/.test(source.text)) collectCalls(source);
  }
  importedModules.set(program, targets);
  return targets;
}

function hasOtherComponentUse(component: FunctionDeclaration, context: SecurityRuleContext): boolean {
  const { program, checker } = context;
  const file = component.getSourceFile();
  if (
    component.name &&
    referencesOf(component.name, file, checker).some(
      (reference) => !ts.findAncestor(reference, (node) => node === component),
    )
  )
    return true;
  return projectImports(program, checker)?.has(file) ?? true;
}

function developmentMessageRouteReason(listener: Node, context: SecurityRuleContext): string | undefined {
  const file = listener.getSourceFile();
  const application = flatRouteFile.exec(normalizeSlashes(file.fileName))?.[1];
  if (!application || !rejectsOutsideDevelopment(file, context.checker)) return;
  const component = ts.findAncestor(
    listener,
    (ancestor): ancestor is FunctionDeclaration =>
      ts.isFunctionDeclaration(ancestor) &&
      ancestor.parent === file &&
      hasExportModifier(ancestor, ts.SyntaxKind.DefaultKeyword),
  );
  if (component && hasFlatRouteRegistration(application, context) && !hasOtherComponentUse(component, context))
    return developmentRouteReason;
}

export { developmentMessageRouteReason };
