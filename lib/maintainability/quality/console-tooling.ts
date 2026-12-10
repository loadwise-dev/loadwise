import ts from 'typescript';
import type { Node, SourceFile } from 'typescript';
import { isPackageToolingEntry } from '../../shared/analysis/execution-context.js';
import { walkNodes } from '../analysis/walk.js';
import { hasModifier } from './modifiers.js';
import { hasBitFlag } from '../../shared/analysis/ast-helpers.js';

const buildHooks = new Set(['buildStart', 'buildEnd', 'generateBundle', 'writeBundle', 'closeBundle']);

function vitePluginTypes(source: SourceFile): Set<string> {
  const types = new Set<string>();
  for (const statement of source.statements) {
    if (
      !ts.isImportDeclaration(statement) ||
      !ts.isStringLiteral(statement.moduleSpecifier) ||
      statement.moduleSpecifier.text !== 'vite'
    )
      continue;
    const imports = statement.importClause?.namedBindings;
    if (!imports || !ts.isNamedImports(imports)) continue;
    for (const specifier of imports.elements) {
      if ((specifier.propertyName ?? specifier.name).text === 'Plugin') types.add(specifier.name.text);
    }
  }
  return types;
}

function returnedBuildHook(owner: Node | undefined, types: ReadonlySet<string>): boolean {
  if (!owner || !ts.isMethodDeclaration(owner) || !ts.isIdentifier(owner.name) || !buildHooks.has(owner.name.text))
    return false;
  const object = owner.parent;
  if (
    !ts.isObjectLiteralExpression(object) ||
    !ts.isReturnStatement(object.parent) ||
    !ts.isBlock(object.parent.parent)
  )
    return false;
  const factory = object.parent.parent.parent;
  if (
    !ts.isFunctionDeclaration(factory) ||
    !ts.isSourceFile(factory.parent) ||
    !factory.type ||
    !ts.isTypeReferenceNode(factory.type) ||
    !ts.isIdentifier(factory.type.typeName) ||
    !types.has(factory.type.typeName.text) ||
    factory.typeParameters?.length
  )
    return false;
  let buildOnly = false;
  for (const property of object.properties) {
    if (ts.isSpreadAssignment(property) || ts.isComputedPropertyName(property.name)) return false;
    if ((ts.isIdentifier(property.name) || ts.isStringLiteral(property.name)) && property.name.text === 'apply') {
      if (
        buildOnly ||
        !ts.isPropertyAssignment(property) ||
        !ts.isStringLiteral(property.initializer) ||
        property.initializer.text !== 'build'
      )
        return false;
      buildOnly = true;
    }
  }
  return buildOnly;
}

// A package script can share a module with a production handler. Only the module body, build hook and
// private helpers used exclusively as direct calls in those contexts establish who consumes the output.
export function toolingConsoleContext(source: SourceFile): (node: Node) => boolean {
  const entry =
    isPackageToolingEntry(source.fileName) &&
    !/\bexports\b/.test(source.text) &&
    !source.statements.some(
      (statement) =>
        ts.isExportDeclaration(statement) ||
        ts.isExportAssignment(statement) ||
        hasModifier(statement, ts.SyntaxKind.ExportKeyword),
    );
  const types = vitePluginTypes(source);
  if (!entry && !types.size) return () => false;
  const privateFunctions = new Map<string, { owner: Node; name: Node; callers: Node[]; escapes: boolean }>();
  for (const statement of source.statements) {
    if (hasModifier(statement, ts.SyntaxKind.ExportKeyword)) continue;
    if (ts.isFunctionDeclaration(statement) && statement.name)
      privateFunctions.set(statement.name.text, {
        owner: statement,
        name: statement.name,
        callers: [],
        escapes: false,
      });
    if (!ts.isVariableStatement(statement) || !hasBitFlag(statement.declarationList.flags, ts.NodeFlags.Const))
      continue;
    for (const decl of statement.declarationList.declarations)
      if (
        ts.isIdentifier(decl.name) &&
        decl.initializer &&
        (ts.isArrowFunction(decl.initializer) || ts.isFunctionExpression(decl.initializer))
      )
        privateFunctions.set(decl.name.text, { owner: decl.initializer, name: decl.name, callers: [], escapes: false });
  }
  const buildContexts = new Map<Node, boolean>();
  function directContext(owner: Node | undefined): boolean {
    if (!owner) return entry;
    if (!buildContexts.has(owner)) buildContexts.set(owner, returnedBuildHook(owner, types));
    return buildContexts.get(owner) === true;
  }
  walkNodes(source, (node) => {
    if (!ts.isIdentifier(node)) return;
    const helper = privateFunctions.get(node.text);
    if (!helper || node === helper.name) return;
    const parent = node.parent;
    if (ts.isCallExpression(parent) && parent.expression === node) helper.callers.push(parent);
    else helper.escapes = true;
  });
  const toolOnly = new Set(
    [...privateFunctions.values()]
      .filter(
        (helper) =>
          !helper.escapes &&
          helper.callers.length &&
          helper.callers.every((call) => directContext(ts.findAncestor(call, ts.isFunctionLike))),
      )
      .map((helper) => helper.owner),
  );
  return (node) => {
    const owner = ts.findAncestor(node, ts.isFunctionLike);
    return directContext(owner) || (owner !== undefined && toolOnly.has(owner));
  };
}
