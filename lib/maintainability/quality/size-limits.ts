import { testPathKindInProject } from '../../shared/analysis/execution-context.js';
import ts from 'typescript';
import { hasBitMask } from '../../shared/analysis/ast-helpers.js';
import { searchNodes, walkNodes } from '../analysis/walk.js';
import { hasModifier } from './modifiers.js';
import { functionAnchor } from './functions.js';
import { generatedSource } from './duplicates.js';
import { isVendoredMinified } from '../../shared/analysis/execution-context.js';
import { defaultLimits } from './limits.js';
import type {
  ClassLikeDeclaration,
  ConstructorDeclaration,
  Node,
  ParameterDeclaration,
  SignatureDeclaration,
  SourceFile,
} from 'typescript';
import type { LocatedFinding } from '../types/module-graph.js';
import type { AnalysisLimits } from '../types/policy.js';
import { normalizeSlashes } from '../../shared/system/posix-path.js';

// Lines that hold at least one token, so comments and blank lines are not counted.
function linesOfCode(sourceFile: SourceFile, root: Node = sourceFile): number {
  const codeLines = new Set<number>();
  const pending: Node[] = [root];
  for (let node = pending.pop(); node; node = pending.pop()) {
    if (ts.isJSDoc(node) || node.kind === ts.SyntaxKind.EndOfFileToken) continue;
    const children = node.getChildren(sourceFile);
    if (children.length) {
      // Spreading a list of hundreds of thousands of children into push() overflows the call stack.
      for (const child of children) pending.push(child);
      continue;
    }
    const first = sourceFile.getLineAndCharacterOfPosition(node.getStart(sourceFile)).line;
    const last = sourceFile.getLineAndCharacterOfPosition(node.end).line;
    for (let line = first; line <= last; line++) codeLines.add(line);
  }
  return codeLines.size;
}

function literalRows(initializer: ts.Expression): ts.ArrayLiteralExpression | undefined {
  const rows =
    ts.isCallExpression(initializer) &&
    ts.isPropertyAccessExpression(initializer.expression) &&
    initializer.expression.name.text === 'map'
      ? initializer.expression.expression
      : initializer;
  if (!ts.isArrayLiteralExpression(rows) || !rows.elements.every(ts.isObjectLiteralExpression)) return;
  const dynamic = searchNodes(rows, (node) => {
    if (ts.isArrayLiteralExpression(node) || ts.isObjectLiteralExpression(node) || ts.isPropertyAssignment(node))
      return;
    if (ts.isIdentifier(node) && ts.isPropertyAssignment(node.parent) && node.parent.name === node) return;
    if (ts.isNumericLiteral(node) || ts.isStringLiteralLike(node) || node.kind === ts.SyntaxKind.NullKeyword) return;
    if (node.kind !== ts.SyntaxKind.TrueKeyword && node.kind !== ts.SyntaxKind.FalseKeyword) return 'stop';
  });
  if (!dynamic) return rows;
}

// Keeping a migration's data snapshot beside its rollback can be intentional.
// Count the mapping callback and all other executable code against the limit.
function migrationTableContext(source: SourceFile, file: string, lines: number, limit: number): string | undefined {
  if (limit !== defaultLimits.largeModuleLines || !/(?:^|\/)migrations\//i.test(normalizeSlashes(file))) return;
  const exports = source.statements
    .filter(ts.isFunctionDeclaration)
    .filter((statement) => statement.body && hasModifier(statement, ts.SyntaxKind.ExportKeyword))
    .map((statement) => statement.name?.text);
  if (!exports.includes('up') || !exports.includes('down')) return;
  for (const statement of source.statements) {
    if (!ts.isVariableStatement(statement)) continue;
    if (!hasBitMask(statement.declarationList.flags, ts.NodeFlags.BlockScoped, ts.NodeFlags.Const)) continue;
    for (const declaration of statement.declarationList.declarations) {
      const rows = declaration.initializer && literalRows(declaration.initializer);
      if (!rows) continue;
      const tableLines = linesOfCode(source, rows);
      // The opening and closing brackets can share lines with other statements.
      const sharedBoundaryLines = 2;
      if (tableLines > limit && lines - tableLines + sharedBoundaryLines <= limit)
        return 'A static table accounts for the excess lines in this migration. Keeping historical data with the rollback can be intentional.';
    }
  }
}

// Count implementations. Overload signatures and abstract members have no body. A getter
// and setter with their own bodies each contribute one implementation.
function behaviourMembers(classNode: ClassLikeDeclaration): number {
  return classNode.members.filter((member) => {
    if (ts.isPropertyDeclaration(member)) {
      const value = member.initializer && ts.skipOuterExpressions(member.initializer);
      return value && (ts.isArrowFunction(value) || ts.isFunctionExpression(value));
    }
    return (
      (ts.isMethodDeclaration(member) ||
        ts.isGetAccessor(member) ||
        ts.isSetAccessor(member) ||
        ts.isConstructorDeclaration(member)) &&
      member.body !== undefined
    );
  }).length;
}

// Constructor parameter lists are injection lists when a decorator or parameter property is
// involved.
function isInjectionConstructor(node: Node): boolean {
  return (
    ts.isConstructorDeclaration(node) &&
    (Boolean(ts.getDecorators(node.parent)?.length) ||
      node.parameters.some((parameter) => ts.getDecorators(parameter)?.length || ts.getModifiers(parameter)?.length))
  );
}

// Decorated parameters (`@Body()`, `@Param()`) are filled in by a framework rather than chosen by a
// caller.
function callerSuppliedParameters(node: SignatureDeclaration): ParameterDeclaration[] {
  return node.parameters.filter(
    (parameter: ParameterDeclaration) =>
      !ts.getDecorators(parameter)?.length && !(ts.isIdentifier(parameter.name) && parameter.name.text === 'this'),
  );
}

// A spread or computed key can replace any of the fields that identify a provider.
function nestFields(object: Node): Map<string, ts.Expression> | undefined {
  if (!ts.isObjectLiteralExpression(object)) return;
  const fields = new Map<string, ts.Expression>();
  for (const property of object.properties) {
    if (!ts.isPropertyAssignment(property)) return;
    const { name, initializer } = property;
    if (!(ts.isIdentifier(name) || ts.isStringLiteral(name)) || fields.has(name.text)) return;
    fields.set(name.text, initializer);
  }
  return fields;
}

function isNestModuleMetadata(source: SourceFile, metadata: Node): boolean {
  const call = metadata.parent;
  if (
    !ts.isCallExpression(call) ||
    call.questionDotToken ||
    call.arguments.length !== 1 ||
    call.arguments[0] !== metadata
  )
    return false;
  if (!ts.isIdentifier(call.expression) || !ts.isDecorator(call.parent)) return false;
  // A nested class could see a local binding shadowing the imported decorator.
  const declaration = call.parent.parent;
  const local = call.expression.text;
  if (!ts.isClassDeclaration(declaration) || declaration.parent !== source || declaration.name?.text === local)
    return false;
  return source.statements.some((statement) => {
    if (!ts.isImportDeclaration(statement) || !ts.isStringLiteral(statement.moduleSpecifier)) return false;
    const clause = statement.importClause;
    if (statement.moduleSpecifier.text !== '@nestjs/common' || !clause?.namedBindings || clause.isTypeOnly)
      return false;
    return (
      ts.isNamedImports(clause.namedBindings) &&
      clause.namedBindings.elements.some(
        (item) => !item.isTypeOnly && item.name.text === local && (item.propertyName ?? item.name).text === 'Module',
      )
    );
  });
}

function isNestToken(token: ts.Expression | undefined): boolean {
  return !!token && (ts.isStringLiteral(token) || (ts.isIdentifier(token) && token.text !== 'undefined'));
}

// Nest calls a factory with one positional argument for each entry in its inject array.
function isInjectedFactory(source: SourceFile, node: SignatureDeclaration): boolean {
  if (!(ts.isArrowFunction(node) || ts.isFunctionExpression(node)) || !ts.isPropertyAssignment(node.parent))
    return false;
  const provider = node.parent.parent;
  const providers = provider.parent;
  if (!ts.isArrayLiteralExpression(providers) || !ts.isPropertyAssignment(providers.parent)) return false;
  const fields = nestFields(provider);
  if (fields?.get('useFactory') !== node || !isNestToken(fields.get('provide'))) return false;
  if (fields.has('useClass') || fields.has('useValue') || fields.has('useExisting')) return false;
  if (providers.elements.some((entry) => ts.isSpreadElement(entry) || ts.isOmittedExpression(entry))) return false;
  const inject = fields.get('inject');
  if (!inject || !ts.isArrayLiteralExpression(inject) || inject.elements.length !== node.parameters.length)
    return false;
  if (
    !inject.elements.every(isNestToken) ||
    !node.parameters.every(
      (parameter) =>
        ts.isIdentifier(parameter.name) &&
        parameter.name.text !== 'this' &&
        !parameter.initializer &&
        !parameter.dotDotDotToken &&
        !parameter.questionToken &&
        !parameter.modifiers?.length,
    )
  )
    return false;
  const metadata = providers.parent.parent;
  return nestFields(metadata)?.get('providers') === providers && isNestModuleMetadata(source, metadata);
}

// False when a parameter is not a plain injected property, so the class keeps other state.
function collectInjectedNames(constructor: ConstructorDeclaration, injected: Set<string>): boolean {
  for (const parameter of constructor.parameters) {
    if (!ts.getModifiers(parameter)?.length || !ts.isIdentifier(parameter.name)) return false;
    injected.add(parameter.name.text);
  }
  return true;
}

// A `*Repository` whose only state is its injected clients and whose methods are separate queries
// over them has no shared mutable state to split along, so a long list of queries can be cohesive.
function statelessRepositoryContext(classNode: ClassLikeDeclaration): string | undefined {
  if (!classNode.name || !classNode.name.text.endsWith('Repository')) return;
  const injected = new Set<string>();
  const ownMethods = new Set<string>();
  for (const member of classNode.members) {
    if (ts.isConstructorDeclaration(member)) {
      if (!collectInjectedNames(member, injected)) return;
    } else if (ts.isMethodDeclaration(member) && ts.isIdentifier(member.name)) ownMethods.add(member.name.text);
    else if (!ts.isSemicolonClassElement(member)) return;
  }
  if (!injected.size) return;
  const touchesOtherState = searchNodes(classNode, (node) => {
    if (!ts.isPropertyAccessExpression(node) || node.expression.kind !== ts.SyntaxKind.ThisKeyword) return;
    return injected.has(node.name.text) || ownMethods.has(node.name.text) ? undefined : 'stop';
  });
  if (touchesOtherState) return;
  return 'A repository that keeps no state beyond its injected clients groups independent queries over one data source. Splitting it only helps if the queries serve separate responsibilities.';
}

function checkSizeLimits(
  sourceFile: SourceFile,
  file: string,
  limits: AnalysisLimits = defaultLimits,
  isGenerated?: boolean,
): LocatedFinding[] {
  if (
    testPathKindInProject(sourceFile.fileName, () => file) ||
    (isGenerated ?? Boolean(generatedSource(sourceFile, file)))
  )
    return [];
  const findings: LocatedFinding[] = [];
  function report(node: Node, ruleId: string, message: string, contextualReason?: string): void {
    const position = sourceFile.getLineAndCharacterOfPosition(node.getStart(sourceFile));
    findings.push({
      file,
      line: position.line + 1,
      column: position.character + 1,
      ruleId,
      message,
      ...(contextualReason && { contextualReason }),
    });
  }

  if (
    isVendoredMinified(file) ||
    /(?:^|\/)(?:vendors?|third[-_]party|assets\/private)\/.*\.js$/i.test(normalizeSlashes(file))
  ) {
    return findings;
  }
  const lineCount = sourceFile.getLineStarts().length;
  if (lineCount > limits.largeModuleLines) {
    const lines = linesOfCode(sourceFile);
    if (lines > limits.largeModuleLines) {
      const contextualReason = migrationTableContext(sourceFile, file, lines, limits.largeModuleLines);
      findings.push({
        file,
        line: 1,
        column: 1,
        ruleId: 'large-module',
        ...(contextualReason && { contextualReason }),
        message: `This module has ${lines} lines of code (limit ${limits.largeModuleLines}, comments and blank lines excluded). A file this long mixes responsibilities and is hard to navigate. Split it by responsibility into modules that each have one reason to change, and keep the current file as the entry point that re-exports them if callers depend on it.`,
      });
    }
  }

  walkNodes(sourceFile, (node: Node) => {
    if (ts.isClassLike(node)) {
      const count = behaviourMembers(node);
      if (count > limits.largeClassMembers) {
        report(
          node.name ?? node,
          'large-class',
          `This class has ${count} methods and accessors (limit ${limits.largeClassMembers}). A class this wide usually owns several responsibilities. Group the methods that share state into their own classes and have this one delegate to them.`,
          statelessRepositoryContext(node),
        );
      } else if (limits.maxClassLines !== undefined) {
        const lines = linesOfCode(sourceFile, node);
        if (lines > limits.maxClassLines) {
          report(
            node.name ?? node,
            'large-class',
            `This class has ${lines} lines of code (limit ${limits.maxClassLines}, comments and blank lines excluded). Split responsibilities into smaller classes.`,
          );
        }
      }
      return;
    }
    if (!ts.isFunctionLike(node) || !('body' in node) || !node.body || isInjectionConstructor(node)) return;
    const count = callerSuppliedParameters(node).length;
    if (count > limits.longParameterCount && !isInjectedFactory(sourceFile, node)) {
      report(
        functionAnchor(node, node.parent),
        'long-parameter-list',
        `This function takes ${count} parameters (limit ${limits.longParameterCount}). Long positional lists are easy to call in the wrong order. Group related parameters into one options object, and make the call sites name each value.`,
      );
    }
  });
  return findings;
}

export { checkSizeLimits };
