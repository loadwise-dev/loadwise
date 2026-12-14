import ts from 'typescript';
import { declaredName } from '../architecture/architecture.js';
import { walkNodes } from '../analysis/walk.js';
import { hasModifier } from '../quality/modifiers.js';
import { bindingNames } from './module-usage-dynamic.js';
import { importBindingsOf } from './unused-bindings.js';
import type { ClassElement, Identifier, Node, SignatureDeclaration, Statement } from 'typescript';

// A declared export: its exported name and the node that names it.
interface DeclaredExport {
  name: string;
  node: Node;
}

function declaredExports(statement: Statement): DeclaredExport[] {
  if (!hasModifier(statement, ts.SyntaxKind.ExportKeyword)) return [];
  if (hasModifier(statement, ts.SyntaxKind.DefaultKeyword))
    return [{ name: 'default', node: declaredName(statement) ?? statement }];
  if (ts.isVariableStatement(statement))
    return statement.declarationList.declarations
      .flatMap((declaration) => bindingNames(declaration.name))
      .map((name) => ({ name: name.text, node: name }));
  const name = declaredName(statement);
  if (name && ts.isIdentifier(name)) return [{ name: name.text, node: name }];
  return [];
}

function functionSignature(declaration: SignatureDeclaration): Node[] {
  return [
    ...(declaration.typeParameters ?? []),
    ...declaration.parameters.flatMap((parameter) => (parameter.type ? [parameter.type] : [])),
    ...(declaration.type ? [declaration.type] : []),
  ];
}

function isPrivateMember(member: ClassElement): boolean {
  return (
    hasModifier(member, ts.SyntaxKind.PrivateKeyword) || Boolean(member.name && ts.isPrivateIdentifier(member.name))
  );
}

function memberSignature(member: ClassElement): Node[] {
  if (isPrivateMember(member)) return [];
  if (ts.isFunctionLike(member)) return functionSignature(member);
  if (!ts.isPropertyDeclaration(member)) return [];
  return member.type ? [member.type] : [];
}

// The parts of an exported declaration a consumer sees: its type, its parameter and return types,
// the public members and base classes of a class. A name used there is part of the export's public
// contract.
function signatureParts(statement: Statement): Node[] {
  if (ts.isInterfaceDeclaration(statement) || ts.isTypeAliasDeclaration(statement)) return [statement];
  if (ts.isFunctionDeclaration(statement)) return functionSignature(statement);
  if (ts.isClassDeclaration(statement))
    return [
      ...(statement.typeParameters ?? []),
      ...(statement.heritageClauses ?? []),
      ...statement.members.flatMap(memberSignature),
    ];
  return [];
}

// A type name, `typeof X`, or any reference inside a base-class expression such as `extends
// createZodDto(Schema)`.
function isContractReference(identifier: Identifier): boolean {
  const parent = identifier.parent;
  if (ts.isTypeReferenceNode(parent) || ts.isTypeQueryNode(parent) || ts.isExpressionWithTypeArguments(parent))
    return true;
  if (ts.isQualifiedName(parent)) return parent.left === identifier;
  if (ts.isPropertyAccessExpression(parent) && parent.name === identifier) return false;
  return Boolean(ts.findAncestor(identifier, ts.isHeritageClause));
}

function declarationSignatures(
  statement: Statement,
  exportsByLocal: ReadonlyMap<string, string[]>,
): { owner: string; parts: Node[] }[] {
  if (ts.isVariableStatement(statement)) {
    return statement.declarationList.declarations.flatMap((declaration) => {
      const owners = bindingNames(declaration.name).flatMap((name) => exportsByLocal.get(name.text) ?? []);
      if (!owners.length) return [];
      const initializer = declaration.initializer && ts.skipOuterExpressions(declaration.initializer);
      const functionParts = initializer && ts.isFunctionLike(initializer) ? functionSignature(initializer) : [];
      const parts = [...(declaration.type ? [declaration.type] : []), ...functionParts];
      if (parts.length === 0) return [];
      return owners.map((owner) => ({ owner, parts }));
    });
  }
  const local = declaredName(statement);
  if (local && ts.isIdentifier(local))
    return (exportsByLocal.get(local.text) ?? []).map((owner) => ({ owner, parts: signatureParts(statement) }));
  return hasModifier(statement, ts.SyntaxKind.DefaultKeyword)
    ? [{ owner: 'default', parts: signatureParts(statement) }]
    : [];
}

// For each exported declaration, the other exports whose signature names it.
function signatureExposure(statements: readonly Statement[]): Map<string, Set<string>> {
  const exportsByLocal = new Map<string, string[]>();
  function indexExport(local: Node, name: string): void {
    if (!ts.isIdentifier(local)) return;
    const names = exportsByLocal.get(local.text) ?? [];
    names.push(name);
    exportsByLocal.set(local.text, names);
  }
  for (const statement of statements) {
    for (const { name, node } of declaredExports(statement)) indexExport(node, name);
    if (!ts.isExportDeclaration(statement) || statement.moduleSpecifier) continue;
    const clause = statement.exportClause;
    if (!clause || !ts.isNamedExports(clause)) continue;
    for (const item of clause.elements) indexExport(item.propertyName ?? item.name, item.name.text);
  }
  // Forwarded types remain available from their declaring module even without a local re-export.
  for (const statement of statements) {
    if (ts.isImportDeclaration(statement))
      for (const { name } of importBindingsOf(statement)) exportsByLocal.delete(name);
    if (ts.isImportEqualsDeclaration(statement)) exportsByLocal.delete(statement.name.text);
  }
  const exposedBy = new Map<string, Set<string>>();
  if (!exportsByLocal.size) return exposedBy;
  for (const statement of statements) {
    for (const { owner, parts } of declarationSignatures(statement, exportsByLocal)) {
      for (const part of parts) {
        walkNodes(part, (node: Node) => {
          if (!ts.isIdentifier(node)) return;
          const names = exportsByLocal.get(node.text);
          if (!names || !isContractReference(node)) return;
          for (const inner of names) {
            if (inner === owner) continue;
            const owners = exposedBy.get(inner) ?? new Set<string>();
            owners.add(owner);
            exposedBy.set(inner, owners);
          }
        });
      }
    }
  }
  return exposedBy;
}

export { declaredExports, signatureExposure };
