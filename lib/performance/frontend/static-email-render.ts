import { hasUseClientDirective } from '../../shared/analysis/execution-context.js';
import { isConstDeclaration } from '../../shared/analysis/ast-helpers.js';
import { ts } from '../engine/compiler.js';
import { referencesOf, singleUseConstValue, unwrapExpression } from '../../shared/analysis/ast-semantics.js';
import type {
  ExportDeclaration,
  Identifier,
  ImportDeclaration,
  Node,
  SourceFile,
  VariableDeclaration,
} from 'typescript';
import type { CheckerAdapter, PerformanceRuleContext, ProgramAdapter } from '../../shared/types.js';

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

function staticRegistryUse(statement: ImportDeclaration, checker: CheckerAdapter): boolean {
  const binding = statement.importClause?.namedBindings;
  if (!binding || !ts.isNamespaceImport(binding) || statement.importClause?.name || reexported(binding.name))
    return false;
  const file = statement.getSourceFile();
  const uses = referencesOf(binding.name, file, checker).filter((ref) => !ts.isTypeQueryNode(ref.parent));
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
  const calls = referencesOf(local.name, file, checker);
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
const consumersByProgram = new WeakMap<ProgramAdapter, Consumers>();

function unknownConsumer(file: SourceFile, consumers: Consumers, checker: CheckerAdapter): boolean {
  if (!/\b(?:require|import)\s*[(/]/.test(file.text)) return false;
  function visit(node: Node): boolean {
    if (
      ts.isCallExpression(node) &&
      (node.expression.kind === ts.SyntaxKind.ImportKeyword ||
        (ts.isIdentifier(node.expression) && node.expression.text === 'require'))
    ) {
      const spec = node.arguments[0];
      if (!spec || !ts.isStringLiteralLike(spec)) return true;
      const target = checker.getSymbolAtLocation(spec)?.declarations?.[0];
      if (target && ts.isSourceFile(target)) consumers.set(target, null);
      // require() may lack a symbol even when a local module exists.
      if (spec.text.startsWith('.') && ts.isIdentifier(node.expression)) return true;
    }
    return ts.forEachChild(node, visit) ?? false;
  }
  return visit(file);
}

// Build the reverse import index only for programs with a nested email component.
// A second runtime consumer or a dynamic load can mount the template interactively.
function indexConsumers(program: ProgramAdapter, checker: CheckerAdapter): Consumers {
  const cached = consumersByProgram.get(program);
  if (cached) return cached;
  const consumers: Consumers = new Map();
  const files = program.getToolingSourceFiles?.() ?? program.getSourceFiles?.() ?? [];
  for (const file of files) {
    if (file.isDeclarationFile) continue;
    if (unknownConsumer(file, consumers, checker)) {
      consumers.clear();
      break;
    }
    for (const statement of file.statements) {
      if (ts.isImportEqualsDeclaration(statement) && !statement.isTypeOnly) {
        consumers.clear();
        consumersByProgram.set(program, consumers);
        return consumers;
      }
      if (!ts.isImportDeclaration(statement) && !ts.isExportDeclaration(statement)) continue;
      if (ts.isImportDeclaration(statement) ? statement.importClause?.isTypeOnly : statement.isTypeOnly) continue;
      const spec = statement.moduleSpecifier;
      if (!spec) continue;
      const declarations = checker.getSymbolAtLocation(spec)?.declarations;
      const target = declarations?.[0];
      if (!target || !ts.isSourceFile(target) || target.isDeclarationFile) continue;
      const mixed = consumers.has(target) || declarations?.length !== 1 || hasUseClientDirective(file);
      consumers.set(target, mixed ? null : statement);
    }
  }
  consumersByProgram.set(program, consumers);
  return consumers;
}

export function staticEmailReason(declaration: VariableDeclaration, { checker, program }: PerformanceRuleContext) {
  const name = declaration.name;
  if (!ts.isIdentifier(name) || !name.text.endsWith('Email')) return;
  const file = name.getSourceFile();
  if (
    !isConstDeclaration(declaration) ||
    !ts.isVariableStatement(declaration.parent.parent) ||
    declaration.parent.parent.parent !== file ||
    !declaration.parent.parent.modifiers?.some((m) => m.kind === ts.SyntaxKind.ExportKeyword) ||
    hasUseClientDirective(file) ||
    reexported(name) ||
    referencesOf(name, file, checker).length
  )
    return;
  const consumers = indexConsumers(program, checker);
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
    return 'The observed email template registry passes this component to renderToStaticMarkup. Static HTML has no mounted subtree to remount. Check for interactive consumers outside this scan.';
  }
}
