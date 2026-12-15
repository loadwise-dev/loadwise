import { hasUseClientDirective } from '../../shared/analysis/execution-context.js';
import { isConstDeclaration } from '../../shared/analysis/ast-helpers.js';
import { isTypeOnlyReference } from '../../shared/analysis/ast-const-references.js';
import { ts } from '../../shared/analysis/compiler.js';
import {
  referencesOf,
  singleUseConstValue,
  staticMemberName,
  unwrapExpression,
} from '../../shared/analysis/ast-semantics.js';
import { fileKey } from '../../shared/system/file-key.js';
import type {
  ExportDeclaration,
  Expression,
  Identifier,
  ImportDeclaration,
  Node,
  SourceFile,
  VariableDeclaration,
  FunctionDeclaration,
} from 'typescript';
import type { CheckerAdapter, PerformanceRuleContext, ProgramAdapter } from '../../shared/types.js';

export const staticEmailContext =
  'The observed email template registry passes this component to renderToStaticMarkup. Static HTML has no mounted subtree to remount. Check for interactive consumers outside this scan.';

function emailSource(file: string) {
  return /Email\.[jt]sx$/i.test(file) && !/[/\\]node_modules[/\\]/i.test(file);
}

function staticRenderer(name: Identifier, checker: CheckerAdapter): boolean {
  const access = singleUseConstValue(name, checker);
  if (!access || !ts.isPropertyAccessExpression(access) || access.name.text !== 'default') return false;
  const awaited = unwrapExpression(access.expression);
  if (!ts.isAwaitExpression(awaited) || !ts.isCallExpression(awaited.expression)) return false;
  const { expression, arguments: args } = awaited.expression;
  return (
    expression.kind === ts.SyntaxKind.ImportKeyword &&
    args.length === 1 &&
    ts.isStringLiteral(args[0]) &&
    args[0].text === 'react-dom/server'
  );
}

// A local export specifier can resolve to the exported alias instead of the original binding.
function reexported(name: Identifier): boolean {
  return name
    .getSourceFile()
    .statements.some(
      (statement) =>
        ts.isExportDeclaration(statement) &&
        !statement.moduleSpecifier &&
        !statement.isTypeOnly &&
        statement.exportClause &&
        ts.isNamedExports(statement.exportClause) &&
        statement.exportClause.elements.some((e) => !e.isTypeOnly && (e.propertyName ?? e.name).text === name.text),
    );
}

function runtimeReferences(name: Identifier, checker: CheckerAdapter) {
  return referencesOf(name, name.getSourceFile(), checker).filter((reference) => !isTypeOnlyReference(reference));
}

function staticRegistryUse(statement: ImportDeclaration, checker: CheckerAdapter): boolean {
  const binding = statement.importClause?.namedBindings;
  if (!binding || !ts.isNamespaceImport(binding) || statement.importClause?.name || reexported(binding.name))
    return false;
  const uses = runtimeReferences(binding.name, checker);
  if (uses.length !== 1) return false;
  const read = uses[0].parent;
  if (!ts.isElementAccessExpression(read) || read.expression !== uses[0] || !ts.isIdentifier(read.argumentExpression))
    return false;
  const key = checker.getSymbolAtLocation(read.argumentExpression)?.valueDeclaration;
  if (!key || !ts.isParameter(key) || !key.type || key.initializer) return false;
  const keyType = ts.isTypeReferenceNode(key.type)
    ? checker.getSymbolAtLocation(key.type.typeName)?.declarations?.[0]
    : key.type;
  const constraint = keyType && ts.isTypeParameterDeclaration(keyType) ? keyType.constraint : keyType;
  if (
    !constraint ||
    !ts.isTypeOperatorNode(constraint) ||
    constraint.operator !== ts.SyntaxKind.KeyOfKeyword ||
    !ts.isTypeQueryNode(constraint.type) ||
    checker.getSymbolAtLocation(constraint.type.exprName) !== checker.getSymbolAtLocation(binding.name)
  )
    return false;
  const local = read.parent;
  if (!ts.isVariableDeclaration(local) || !ts.isIdentifier(local.name)) return false;
  const calls = runtimeReferences(local.name, checker);
  if (calls.length !== 1 || singleUseConstValue(calls[0], checker) !== read) return false;
  const render = calls[0].parent;
  if (!ts.isCallExpression(render) || render.expression !== calls[0]) return false;
  const output = render.parent;
  if (!ts.isCallExpression(output) || output.arguments[0] !== render) return false;
  const method = output.expression;
  return (
    ts.isPropertyAccessExpression(method) &&
    method.name.text === 'renderToStaticMarkup' &&
    ts.isIdentifier(method.expression) &&
    staticRenderer(method.expression, checker)
  );
}

type Consumers = Map<SourceFile, ImportDeclaration | ExportDeclaration | null>;
const consumersByProgram = new WeakMap<ProgramAdapter, { consumers: Consumers; uncertain: boolean }>();

function isLoader(callee: Expression): boolean {
  if (callee.kind === ts.SyntaxKind.ImportKeyword) return true;
  const ref = unwrapExpression(callee);
  if (ts.isIdentifier(ref)) return ref.text === 'require';
  return (
    (ts.isPropertyAccessExpression(ref) || ts.isElementAccessExpression(ref)) &&
    staticMemberName(ref) === 'require' &&
    ts.isIdentifier(ref.expression) &&
    ref.expression.text === 'module'
  );
}

function unknownConsumer(file: SourceFile, consumers: Consumers, checker: CheckerAdapter): boolean {
  if (!/\bimport\s*[(/]|\brequire\b/.test(file.text)) return false;
  let uncertain = false;
  function visit(node: Node): void {
    if (ts.isCallExpression(node) && isLoader(node.expression)) {
      const spec = node.arguments[0];
      if (!spec || !ts.isStringLiteralLike(spec)) {
        uncertain = true;
        return;
      }
      const target = checker.getSymbolAtLocation(spec)?.declarations?.[0];
      if (target && ts.isSourceFile(target)) consumers.set(target, null);
      // require() may lack a symbol even when a local module exists.
      if (spec.text.startsWith('.') && !target) uncertain = true;
    }
    ts.forEachChild(node, visit);
  }
  visit(file);
  return uncertain;
}

function erased(statement: ImportDeclaration | ExportDeclaration, verbatim: boolean): boolean {
  if (ts.isImportDeclaration(statement)) {
    const clause = statement.importClause;
    if (clause?.isTypeOnly) return true;
    const named = clause?.namedBindings;
    return (
      !verbatim &&
      !clause?.name &&
      !!named &&
      ts.isNamedImports(named) &&
      named.elements.length > 0 &&
      named.elements.every((e) => e.isTypeOnly)
    );
  }
  const named = statement.exportClause;
  return (
    statement.isTypeOnly ||
    (!verbatim &&
      !!named &&
      ts.isNamedExports(named) &&
      named.elements.length > 0 &&
      named.elements.every((e) => e.isTypeOnly))
  );
}

// Build the reverse import index only for programs that include email templates.
// A second runtime consumer or a dynamic load can mount the template interactively.
function indexConsumers(program: ProgramAdapter, checker: CheckerAdapter) {
  const cached = consumersByProgram.get(program);
  if (cached) return cached;
  const consumers: Consumers = new Map();
  const verbatim = !!program.getCompilerOptions().verbatimModuleSyntax;
  const files = program.getToolingSourceFiles?.() ?? program.getSourceFiles?.() ?? [];
  const imports: (ImportDeclaration | ExportDeclaration)[] = [];
  const specs: Expression[] = [];
  let uncertain = false;
  for (const file of files) {
    if (file.isDeclarationFile) continue;
    if (unknownConsumer(file, consumers, checker)) uncertain = true;
    for (const statement of file.statements) {
      if (ts.isImportEqualsDeclaration(statement) && !statement.isTypeOnly) {
        uncertain = true;
        continue;
      }
      if (!ts.isImportDeclaration(statement) && !ts.isExportDeclaration(statement)) continue;
      if (erased(statement, verbatim)) continue;
      if (!statement.moduleSpecifier) continue;
      imports.push(statement);
      specs.push(statement.moduleSpecifier);
    }
  }
  const symbols = checker.getSymbolsAtLocations?.(specs) ?? specs.map((spec) => checker.getSymbolAtLocation(spec));
  imports.forEach((statement, index) => {
    const declarations = symbols[index]?.declarations;
    const target = declarations?.[0];
    if (!target || !ts.isSourceFile(target) || target.isDeclarationFile) return;
    const mixed =
      consumers.has(target) || declarations?.length !== 1 || hasUseClientDirective(statement.getSourceFile());
    consumers.set(target, mixed ? null : statement);
  });
  const result = { consumers, uncertain };
  consumersByProgram.set(program, result);
  return result;
}

// A workspace may load the same template through the same renderer in many projects.
// Compare the actual import sites without retaining compiler objects across programs.
export function recordEmailUses(program: ProgramAdapter, record: (file: string, route: string | undefined) => void) {
  const names = program.getSourceFileNames?.() ?? program.getSourceFiles?.().map((s) => s.fileName) ?? [];
  const candidates = names.filter(emailSource);
  if (!candidates.length) return;
  const { consumers } = indexConsumers(program, program.getTypeChecker());
  for (const filename of candidates) {
    const source = program.getSourceFile?.(filename);
    const barrel = source && consumers.get(source);
    const registry = barrel && consumers.get(barrel.getSourceFile());
    if (barrel === undefined && source) continue;
    const route =
      barrel && registry
        ? JSON.stringify([
            fileKey(barrel.getSourceFile().fileName),
            barrel.pos,
            fileKey(registry.getSourceFile().fileName),
            registry.pos,
          ])
        : undefined;
    record(filename, route);
  }
}

export function staticEmailReason(
  declaration: VariableDeclaration | FunctionDeclaration,
  { checker, program }: PerformanceRuleContext,
) {
  const name = declaration.name;
  if (!name || !ts.isIdentifier(name) || !name.text.endsWith('Email')) return;
  const file = name.getSourceFile();
  const statement = ts.isFunctionDeclaration(declaration)
    ? declaration
    : isConstDeclaration(declaration) && ts.isVariableStatement(declaration.parent.parent)
      ? declaration.parent.parent
      : undefined;
  if (
    !emailSource(file.fileName) ||
    !statement ||
    statement.parent !== file ||
    !statement.modifiers?.some((m) => m.kind === ts.SyntaxKind.ExportKeyword) ||
    hasUseClientDirective(file) ||
    reexported(name) ||
    runtimeReferences(name, checker).length
  )
    return;
  const { consumers, uncertain } = indexConsumers(program, checker);
  if (uncertain) return;
  const barrel = consumers.get(file);
  if (
    !barrel ||
    !ts.isExportDeclaration(barrel) ||
    !barrel.exportClause ||
    !ts.isNamedExports(barrel.exportClause) ||
    !barrel.exportClause.elements.some((e) => !e.isTypeOnly && !e.propertyName && e.name.text === name.text)
  )
    return;
  const registry = consumers.get(barrel.getSourceFile());
  if (registry && ts.isImportDeclaration(registry) && staticRegistryUse(registry, checker)) {
    return staticEmailContext;
  }
}
