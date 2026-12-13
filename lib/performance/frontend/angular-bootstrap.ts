import * as bundled from 'typescript';
import { mayChange } from '../collections/collection-bindings.js';
import { ts } from '../../shared/analysis/compiler.js';
import { initializerOf, propertyName, resolvedSymbol } from '../schema/ts-helpers.js';
import { ANGULAR_MODULES, importedName, walkAll, walkSkippingFunctions } from './frontend-helpers.js';
import { collectEdges, exportedConstEnums } from '../../maintainability/architecture/architecture.js';
import type { CheckerAdapter, PerformanceRuleContext, ProgramAdapter } from '../../shared/types.js';
import type {
  ArrowFunction,
  Block,
  CallExpression,
  Expression,
  FunctionDeclaration,
  FunctionExpression,
  Node,
  ReturnStatement,
  SourceFile,
  Statement,
  StringLiteralLike,
  VariableDeclaration,
} from 'typescript';

const angularBrowser = ['@angular/platform-browser'];
const zonelessProviders = new Set(['provideZonelessChangeDetection', 'provideExperimentalZonelessChangeDetection']);
const zonelessByProgram = new WeakMap<ProgramAdapter, ReadonlyMap<string, boolean>>();

function literalValue(expression: Expression | undefined, checker: CheckerAdapter) {
  if (!expression) return;
  const value = ts.skipOuterExpressions(expression);
  return ts.isIdentifier(value) || ts.isPropertyAccessExpression(value) ? initializerOf(value, checker) : value;
}

function hasZonelessProvider(config: Node | undefined, checker: CheckerAdapter): boolean {
  if (!config || !ts.isObjectLiteralExpression(config) || config.properties.some(ts.isSpreadAssignment)) return false;
  const providers = config.properties.find((property) => propertyName(property) === 'providers');
  if (!providers || !ts.isPropertyAssignment(providers)) return false;
  const values = literalValue(providers.initializer, checker);
  if (!values || !ts.isArrayLiteralExpression(values) || values.elements.some(ts.isSpreadElement)) return false;
  const names = values.elements.map((provider) =>
    ts.isCallExpression(provider) ? importedName(provider.expression, checker, ANGULAR_MODULES) : undefined,
  );
  return names.some((name) => name && zonelessProviders.has(name)) && !names.includes('provideZoneChangeDetection');
}

function moduleSource(literal: StringLiteralLike | undefined, checker: CheckerAdapter): SourceFile | undefined {
  if (!literal) return;
  return checker
    .getSymbolAtLocation(literal)
    ?.declarations?.find(
      (declaration): declaration is SourceFile => ts.isSourceFile(declaration) && !declaration.isDeclarationFile,
    );
}

function isRuntimeExport(literal: StringLiteralLike, checker: CheckerAdapter): boolean {
  const statement = literal.parent;
  if (!ts.isExportDeclaration(statement) || !statement.exportClause || !ts.isNamedExports(statement.exportClause))
    return true;
  return statement.exportClause.elements.some((element) => {
    if (element.isTypeOnly) return false;
    const symbol = checker.getSymbolAtLocation(element.propertyName ?? element.name);
    if (!symbol) return true;
    const value = symbol.flags & ts.SymbolFlags.Alias ? checker.getAliasedSymbol(symbol) : symbol;
    return !value.declarations?.length || Boolean(value.flags & ts.SymbolFlags.Value);
  });
}

function originalModuleLiterals(source: SourceFile): ReadonlyMap<number, StringLiteralLike> {
  const literals = new Map<number, StringLiteralLike>();
  walkAll(source, (node) => {
    if (!ts.isStringLiteralLike(node)) return;
    const parent = node.parent;
    if (
      ts.isImportDeclaration(parent) ||
      ts.isExportDeclaration(parent) ||
      ts.isExternalModuleReference(parent) ||
      (ts.isCallExpression(parent) && parent.arguments[0] === node)
    ) {
      literals.set(node.getStart(source), node);
    }
  });
  return literals;
}

function architectureInput(source: SourceFile): SourceFile {
  // Architecture analysis walks bundled nodes. Resolve its specifiers with the active checker
  // using the original, compiler-owned nodes instead of crossing the AST boundary.
  return ts === bundled
    ? source
    : bundled.createSourceFile(source.fileName, source.text, bundled.ScriptTarget.Latest, true);
}

function runtimeDependencies({ program, checker }: PerformanceRuleContext) {
  const options = program.getCompilerOptions();
  const cached = new Map<SourceFile, readonly SourceFile[]>();
  const constEnums = new Map<SourceFile, readonly string[]>();
  return (source: SourceFile): readonly SourceFile[] => {
    const existing = cached.get(source);
    if (existing) return existing;
    const targets = new Map<string, SourceFile>();
    const preserve = options.verbatimModuleSyntax || /\.[cm]?jsx?$/i.test(source.fileName);
    const input = architectureInput(source);
    const original = input === source ? undefined : originalModuleLiterals(source);
    const edges = collectEdges(
      input,
      source.fileName,
      (_specifier, _filename, literal) => {
        if (!literal) return;
        const active = original ? original.get(literal.getStart(input)) : literal;
        if (!active || (!preserve && !isRuntimeExport(active, checker))) return;
        const target = moduleSource(active, checker);
        if (target) targets.set(target.fileName, target);
        return target?.fileName;
      },
      options,
    );
    const dependencies = edges.flatMap(({ to, constEnumNames }) => {
      const target = targets.get(to);
      if (!target) return [];
      if (constEnumNames?.length) {
        const enums = constEnums.get(target) ?? exportedConstEnums(architectureInput(target));
        constEnums.set(target, enums);
        if (constEnumNames.every((name) => enums.includes(name))) return [];
      }
      return [target];
    });
    cached.set(source, dependencies);
    return dependencies;
  };
}

function directFactory(
  call: CallExpression,
  checker: CheckerAdapter,
): ArrowFunction | FunctionExpression | FunctionDeclaration | undefined {
  const callee = ts.skipOuterExpressions(call.expression);
  if (ts.isArrowFunction(callee) || ts.isFunctionExpression(callee)) return callee;
  if (!ts.isIdentifier(callee) && !ts.isPropertyAccessExpression(callee)) return;
  const declaration = resolvedSymbol(callee, checker)?.valueDeclaration;
  if (declaration && ts.isFunctionDeclaration(declaration)) return declaration;
  const value = literalValue(callee, checker);
  if (value && (ts.isArrowFunction(value) || ts.isFunctionExpression(value))) return value;
}

function walkInvokedCalls(source: SourceFile, checker: CheckerAdapter, visit: (call: CallExpression) => void): void {
  const visited = new Set<Node>();
  const pending: Node[] = [source];
  while (pending.length) {
    const root = pending.pop();
    if (!root || visited.has(root)) continue;
    visited.add(root);
    walkSkippingFunctions(root, (node) => {
      if (!ts.isCallExpression(node)) return;
      visit(node);
      const invoked = directFactory(node, checker)?.body;
      const body = invoked && ts.skipOuterExpressions(invoked);
      if (body?.getSourceFile() === source && !ts.isFunctionLike(body)) pending.push(body);
    });
  }
}

function returnedDefault(
  call: CallExpression,
  factory: NonNullable<ReturnType<typeof directFactory>>,
  value: Expression,
  checker: CheckerAdapter,
): Expression | undefined {
  if (!ts.isIdentifier(value) || call.arguments.some(ts.isSpreadElement)) return;
  const binding = resolvedSymbol(value, checker);
  const parameter = factory.parameters
    .slice(call.arguments.length)
    .find((candidate) => candidate === binding?.valueDeclaration);
  if (parameter?.initializer && !mayChange(binding, factory, checker)) return parameter.initializer;
}

function plainRoute(argument: Expression): boolean {
  if (!ts.isObjectLiteralExpression(argument)) return false;
  return argument.properties.every((property) => {
    if (!ts.isPropertyAssignment(property) || ts.isComputedPropertyName(property.name)) return false;
    const value = ts.skipOuterExpressions(property.initializer);
    return ts.isIdentifier(value) || ts.isStringLiteralLike(value) || ts.isArrowFunction(value);
  });
}

function appendedRoutes(statement: Statement, array: VariableDeclaration, checker: CheckerAdapter) {
  if (!ts.isExpressionStatement(statement) || !ts.isCallExpression(statement.expression)) return;
  const call = statement.expression;
  const callee = call.expression;
  if (!ts.isPropertyAccessExpression(callee) || callee.name.text !== 'push' || !ts.isIdentifier(callee.expression))
    return;
  if (resolvedSymbol(callee.expression, checker)?.valueDeclaration === array && call.arguments.every(plainRoute))
    return call.arguments;
}

function returnedArrayAppends(returned: ReturnStatement, body: Block, checker: CheckerAdapter): Expression[] {
  const value = returned.expression && ts.skipOuterExpressions(returned.expression);
  if (!value || !ts.isIdentifier(value) || returned.parent !== body) return [];
  const array = resolvedSymbol(value, checker)?.valueDeclaration;
  if (
    !array ||
    !ts.isVariableDeclaration(array) ||
    !array.initializer ||
    !ts.isArrayLiteralExpression(array.initializer)
  )
    return [];
  const declaration = array.parent;
  if (!ts.isVariableDeclarationList(declaration)) return [];
  const statement = declaration.parent;
  if (
    !ts.isVariableStatement(statement) ||
    declaration.declarations.length !== 1 ||
    !(declaration.flags & ts.NodeFlags.Const) ||
    statement.parent !== body
  )
    return [];
  // Other operations could replace or remove routes. Only an uninterrupted series of
  // appends to this literal local array proves the returned values.
  const from = body.statements.indexOf(statement);
  const to = body.statements.indexOf(returned);
  const appends = body.statements.slice(from + 1, to).map((item) => appendedRoutes(item, array, checker));
  return appends.every((items) => items !== undefined) ? appends.flat() : [];
}

function addFactoryReturns(call: CallExpression, checker: CheckerAdapter, pending: Node[]): boolean {
  const factory = directFactory(call, checker);
  const body = factory?.body;
  if (!factory || !body || body.getSourceFile().isDeclarationFile) return false;
  for (const argument of call.arguments) pending.push(argument);
  const addReturned = (expression: Expression) => {
    const value = ts.skipOuterExpressions(expression);
    pending.push(returnedDefault(call, factory, value, checker) ?? value);
  };
  if (!ts.isBlock(body)) {
    addReturned(body);
    return true;
  }
  walkSkippingFunctions(body, (node) => {
    if (!ts.isReturnStatement(node) || !node.expression) return;
    addReturned(node.expression);
    for (const route of returnedArrayAppends(node, body, checker)) pending.push(route);
  });
  return true;
}

function addConfigReference(node: Node, checker: CheckerAdapter, sources: Set<SourceFile>, pending: Node[]): void {
  const value = initializerOf(node, checker);
  if (!value || value.getSourceFile().isDeclarationFile) {
    // A promise method can be declared in a library, but its receiver can be a lazy import.
    if (ts.isPropertyAccessExpression(node)) pending.push(node.expression);
    return;
  }
  if (ts.isClassDeclaration(value)) sources.add(value.getSourceFile());
  else pending.push(value);
}

// Shared config and routes modules can describe several apps. Follow only the value used by
// this bootstrap, even when resolving an imported alias.
function configSources(config: Node, checker: CheckerAdapter): SourceFile[] {
  const sources = new Set<SourceFile>();
  const visited = new Set<Node>();
  const pending = [config];
  while (pending.length) {
    const node = pending.pop();
    if (!node || visited.has(node) || ts.isTypeNode(node)) continue;
    visited.add(node);
    if (ts.isIdentifier(node) || ts.isPropertyAccessExpression(node)) {
      addConfigReference(node, checker, sources, pending);
      continue;
    }
    if (ts.isCallExpression(node) && node.expression.kind === ts.SyntaxKind.ImportKeyword) {
      const target = node.arguments[0];
      const source = target && ts.isStringLiteralLike(target) && moduleSource(target, checker);
      if (source) sources.add(source);
    }
    if (ts.isCallExpression(node) && addFactoryReturns(node, checker, pending)) continue;
    ts.forEachChild(node, (child) => {
      pending.push(child);
    });
  }
  return [...sources];
}

function reachableSources(roots: SourceFile[], dependencies: (source: SourceFile) => readonly SourceFile[]) {
  const visited = new Set<string>();
  const pending = [...roots];
  while (pending.length) {
    const source = pending.pop();
    if (!source || visited.has(source.fileName)) continue;
    visited.add(source.fileName);
    for (const dependency of dependencies(source)) pending.push(dependency);
  }
  return visited;
}

function bootstrapModes(context: PerformanceRuleContext): ReadonlyMap<string, boolean> {
  const { program, checker } = context;
  const cached = zonelessByProgram.get(program);
  if (cached) return cached;
  const modes = new Map<string, boolean>();
  const dependencies = runtimeDependencies(context);
  const sources = program.getToolingSourceFiles?.() ?? program.getSourceFiles?.() ?? [];
  for (const source of sources) {
    if (source.isDeclarationFile || !source.text.includes('bootstrapApplication')) continue;
    walkInvokedCalls(source, checker, (call) => {
      if (importedName(call.expression, checker, angularBrowser) !== 'bootstrapApplication') return;
      const [component, config] = call.arguments;
      const root = literalValue(component, checker);
      if (!root || !ts.isClassDeclaration(root)) return;
      const value = literalValue(config, checker);
      const roots = [root.getSourceFile()];
      for (const configSource of value ? configSources(value, checker) : []) roots.push(configSource);
      const zoneless = hasZonelessProvider(value, checker);
      for (const filename of reachableSources(roots, dependencies))
        modes.set(filename, zoneless && modes.get(filename) !== false);
    });
  }
  zonelessByProgram.set(program, modes);
  return modes;
}

export function inZonelessAngularApp(source: SourceFile, context: PerformanceRuleContext): boolean {
  return bootstrapModes(context).get(source.fileName) === true;
}
