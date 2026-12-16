import ts from 'typescript';
import { searchNodes, walkNodes } from '../analysis/walk.js';
import { eslintDisabledLines } from '../analysis/source-exclusions.js';
import { hasModifier } from './modifiers.js';
import { testPathKind, testPathKindInProject } from '../../shared/analysis/execution-context.js';
import type { Node, SourceFile } from 'typescript';
import type { Finding } from '../../shared/types.js';

const TYPESCRIPT_FILE = /\.[cm]?tsx?$/i;
// Storybook stories build throwaway props, like tests build mocks.
const STORY_FILE = /\.stories?\.[cm]?[jt]sx?$/i;
const WIDE_TYPE_NAMES = new Set(['Function', 'Object']);
// typescript-eslint names and their oxlint (`typescript/`) spellings, with the Biome rule that matches each set.
const LINT_RULES: Record<EscapeRule, { lint: string[]; biome: string[] }> = {
  'explicit-any': {
    lint: ['@typescript-eslint/no-explicit-any', 'typescript/no-explicit-any', 'no-explicit-any'],
    biome: ['noExplicitAny'],
  },
  'unsafe-wide-type': {
    lint: ['ban-types', 'no-unsafe-function-type', 'no-wrapper-object-types', 'no-empty-object-type'].flatMap(
      (rule) => ['@typescript-eslint/' + rule, 'typescript/' + rule],
    ),
    biome: ['noBannedTypes'],
  },
};
const BIOME_IGNORE = /\/\/\s*biome-ignore\s+lint\/\w+\/(\w+)/g;
// GraphQL Code Generator output declares these helpers; its `Scalars` map is `any` by design.
const CODEGEN_MARKER = /^export type (?:InputMaybe|Exact|MakeOptional)</m;
const GENERATED_HEADER =
  /\b(?:automatically generated|auto-generated|do not (?:edit|modify) (?:this file|it) by hand)\b/i;
const GENERATED_HEADER_CHARACTERS = 1024;
// `any` as a type argument of these containers widens the values the code reads; for other generics it usually
// stands for "any instantiation", which `unknown` cannot replace because of variance.
const CONTAINER_TYPES = new Set([
  'Array',
  'ReadonlyArray',
  'Record',
  'Promise',
  'Map',
  'Set',
  'ReadonlyMap',
  'ReadonlySet',
  'Partial',
  'Readonly',
]);
// Decorator and reflect-metadata APIs receive class constructors, which TypeScript's own decorator types call Function.
const METADATA_API = /\bReflect\.(?:get|getOwn|define|has)Metadata\b|\bSetMetadata\b/;
const LOCAL_REASON = 'Used inside this module only, not in an exported signature or type.';
const ESLINT_REASON = 'The project switched the matching lint rule off for this line.';
const EXISTENTIAL_REASON =
  'Used as a type argument or type parameter default, where `unknown` often fails variance checks.';
const CONSTRUCTOR_FALLBACK_REASON =
  'The constructor helper accepts arbitrary arguments in the fallback when no constructor signature can be inferred.';
const METADATA_REASON = 'Decorator and metadata APIs take class constructors typed as `Function`.';
const FUNCTION_TAG_REASON = 'A typeof tag identifies a function without specifying its parameters or return type.';
// `target: Function`, `entityClass: Function` and `type EntityClassOrSchema = Function | ...` hold class constructors.
const CLASS_HOLDER_NAME = /^target$|class|constructor|ctor/i;

type EscapeRule = 'explicit-any' | 'unsafe-wide-type';

interface Escape {
  ruleId: EscapeRule;
  owner: Node;
  typeText: string;
  typeNodes: Node[];
}

// A parameter or member of a function type or type literal belongs to that type, not to a declaration of its own.
function isPartOfType(node: Node): boolean {
  const { parent } = node;
  if (ts.isTypeNode(node)) return true;
  if (!parent || !ts.isTypeNode(parent)) return false;
  return ts.isParameter(node) || ts.isTypeParameterDeclaration(node) || ts.isNamedTupleMember(node);
}

// `T extends (...args: any[]) => any` and `T extends (infer R)[] ? ...` match "any function" or "any array", which
// `unknown` cannot express because of parameter variance.
function isConstraintPosition(child: Node, parent: Node): boolean {
  return (
    (ts.isTypeParameterDeclaration(parent) && parent.constraint === child) ||
    (ts.isConditionalTypeNode(parent) && parent.extendsType === child)
  );
}

// Members of a type literal still sit in the constraint: `T extends { __typename: any } ? ...`.
function isInsideConstraint(typeNode: Node): boolean {
  for (let node = typeNode; node.parent; node = node.parent) {
    if (isConstraintPosition(node, node.parent)) return true;
    if (!ts.isTypeNode(node.parent) && !ts.isTypeElement(node.parent) && !isPartOfType(node.parent)) return false;
  }
  return false;
}

// The declaration or expression a wide type belongs to: one finding per signature, member, variable or cast.
function ownerOf(typeNode: Node): Node | undefined {
  if (isInsideConstraint(typeNode)) return undefined;
  let node = typeNode;
  while (node.parent && isPartOfType(node.parent)) {
    if (isConstraintPosition(node, node.parent)) return undefined;
    node = node.parent;
  }
  const owner = node.parent;
  if (!owner || isConstraintPosition(node, owner)) return undefined;
  if (ts.isParameter(owner) || ts.isHeritageClause(owner) || ts.isTypeParameterDeclaration(owner)) return owner.parent;
  return owner;
}

type NamedNode =
  | ts.FunctionDeclaration
  | ts.MethodDeclaration
  | ts.VariableDeclaration
  | ts.ClassDeclaration
  | ts.InterfaceDeclaration
  | ts.TypeAliasDeclaration
  | ts.ParameterDeclaration
  | ts.PropertySignature
  | ts.PropertyDeclaration;

function isNamedNode(node: Node): node is NamedNode {
  return (
    ts.isFunctionDeclaration(node) ||
    ts.isMethodDeclaration(node) ||
    ts.isVariableDeclaration(node) ||
    ts.isClassDeclaration(node) ||
    ts.isInterfaceDeclaration(node) ||
    ts.isTypeAliasDeclaration(node) ||
    ts.isParameter(node) ||
    ts.isPropertySignature(node) ||
    ts.isPropertyDeclaration(node)
  );
}

function nameOf(node: Node): string | undefined {
  const name = isNamedNode(node) ? node.name : undefined;
  return name && (ts.isIdentifier(name) || ts.isPrivateIdentifier(name)) ? name.text : undefined;
}

// The body of an overloaded function only has to accept every overload, which callers never see directly.
function isOverloadImplementation(node: Node): boolean {
  // Constructors have no name to compare, so any body-less sibling constructor is an overload.
  if (ts.isConstructorDeclaration(node)) {
    return (
      node.body !== undefined &&
      node.parent.members.some((member) => ts.isConstructorDeclaration(member) && !member.body)
    );
  }
  if (!(ts.isFunctionDeclaration(node) || ts.isMethodDeclaration(node)) || !node.body) return false;
  const name = nameOf(node);
  if (name === undefined) return false;
  const { parent } = node;
  const siblings: readonly Node[] = ts.isClassLike(parent)
    ? parent.members
    : ts.isBlock(parent) || ts.isSourceFile(parent) || ts.isModuleBlock(parent)
      ? parent.statements
      : [];
  return siblings.some(
    (sibling) =>
      sibling !== node &&
      (ts.isFunctionDeclaration(sibling) || ts.isMethodDeclaration(sibling)) &&
      !sibling.body &&
      hasModifier(sibling, ts.SyntaxKind.StaticKeyword) === hasModifier(node, ts.SyntaxKind.StaticKeyword) &&
      nameOf(sibling) === name,
  );
}

function exportedLocalNames(sourceFile: SourceFile): Set<string> {
  const names = new Set<string>();
  for (const statement of sourceFile.statements) {
    if (ts.isExportAssignment(statement) && ts.isIdentifier(statement.expression)) {
      names.add(statement.expression.text);
    }
    if (!ts.isExportDeclaration(statement) || statement.moduleSpecifier) continue;
    const clause = statement.exportClause;
    if (!clause || !ts.isNamedExports(clause)) continue;
    for (const specifier of clause.elements) names.add((specifier.propertyName ?? specifier.name).text);
  }
  return names;
}

function isExported(node: NamedNode, exportedNames: ReadonlySet<string>): boolean {
  if (ts.getCombinedModifierFlags(node) & ts.ModifierFlags.Export) return true;
  const name = nameOf(node);
  return name !== undefined && exportedNames.has(name) && ts.isSourceFile(topLevelStatement(node).parent);
}

function topLevelStatement(node: Node): Node {
  return ts.isVariableDeclaration(node) ? node.parent.parent : node;
}

function isHiddenMember(node: ts.ClassElement): boolean {
  const flags = ts.getCombinedModifierFlags(node);
  return (
    Boolean(flags & (ts.ModifierFlags.Private | ts.ModifierFlags.Protected)) ||
    Boolean(node.name && ts.isPrivateIdentifier(node.name))
  );
}

// Exported functions, types, interfaces and the public members of exported classes form the module's surface,
// where a wide type spreads to every caller.
function isPublicSurface(node: Node, exportedNames: ReadonlySet<string>): boolean {
  if (ts.isParameter(node) || ts.isHeritageClause(node)) return isPublicSurface(node.parent, exportedNames);
  if (ts.isArrowFunction(node) || ts.isFunctionExpression(node)) {
    return ts.isVariableDeclaration(node.parent) && isPublicSurface(node.parent, exportedNames);
  }
  if (ts.isVariableDeclaration(node)) {
    return ts.isVariableDeclarationList(node.parent) && isExported(node, exportedNames);
  }
  if (
    ts.isFunctionDeclaration(node) ||
    ts.isClassDeclaration(node) ||
    ts.isInterfaceDeclaration(node) ||
    ts.isTypeAliasDeclaration(node)
  ) {
    return isExported(node, exportedNames);
  }
  if (ts.isClassElement(node) && ts.isClassLike(node.parent)) {
    return !isHiddenMember(node) && isPublicSurface(node.parent, exportedNames);
  }
  if (ts.isTypeElement(node)) {
    if (ts.isInterfaceDeclaration(node.parent)) return isPublicSurface(node.parent, exportedNames);
    const declaration = ts.findAncestor(
      node.parent,
      (ancestor) => !isPartOfType(ancestor) && !ts.isTypeElement(ancestor),
    );
    return declaration !== undefined && isPublicSurface(declaration, exportedNames);
  }
  return false;
}

function isAssertion(node: Node): node is ts.AsExpression | ts.TypeAssertion {
  return ts.isAsExpression(node) || ts.isTypeAssertionExpression(node);
}

// `value as any as T` is already reported by double-type-assertion.
function isInnerDoubleAssertion(node: Node): boolean {
  let parent = node.parent;
  while (parent && ts.isParenthesizedExpression(parent)) parent = parent.parent;
  return parent !== undefined && isAssertion(parent);
}

// `string & {}` keeps literal autocompletion, `T | {}` and `Cond ? X : {}` mean "or no fields", and `Component<{}>`
// or `<P = {}>` say "no props"; none of them widens a value on its own.
function isIdiomaticEmptyObject(node: ts.TypeLiteralNode): boolean {
  const { parent } = node;
  if (ts.isIntersectionTypeNode(parent) || ts.isUnionTypeNode(parent)) return true;
  // `type ButtonProps = {}` reserves a named extension point with no fields yet.
  if (ts.isTypeAliasDeclaration(parent)) return true;
  // `({}: {}) => ...` takes no props and reads nothing from its argument.
  if (ts.isParameter(parent) && ts.isObjectBindingPattern(parent.name) && parent.name.elements.length === 0) {
    return true;
  }
  if (ts.isConditionalTypeNode(parent) && parent.checkType !== node) return true;
  if (ts.isTypeParameterDeclaration(parent) && parent.default === node) return true;
  return (
    (ts.isTypeReferenceNode(parent) ||
      ts.isExpressionWithTypeArguments(parent) ||
      ts.isCallExpression(parent) ||
      ts.isNewExpression(parent) ||
      ts.isJsxOpeningLikeElement(parent)) &&
    (parent.typeArguments?.includes(node) ?? false)
  );
}

// A file that declares or imports its own `Function` or `Object` type means that type, not the global one.
function declaresName(sourceFile: SourceFile, name: string): boolean {
  return searchNodes(sourceFile, (node) => {
    if (!ts.isIdentifier(node) || node.text !== name) return;
    const { parent } = node;
    if (!('name' in parent) || parent.name !== node) return;
    if (
      ts.isImportClause(parent) ||
      ts.isImportSpecifier(parent) ||
      ts.isImportEqualsDeclaration(parent) ||
      ts.isNamespaceImport(parent) ||
      ts.isClassDeclaration(parent) ||
      ts.isInterfaceDeclaration(parent) ||
      ts.isTypeAliasDeclaration(parent) ||
      ts.isEnumDeclaration(parent) ||
      ts.isVariableDeclaration(parent) ||
      ts.isFunctionDeclaration(parent)
    )
      return 'stop';
  });
}

// `function identity<Object>(value: Object)` names its own type parameter, not the global type.
function isBoundTypeParameter(node: Node, name: string): boolean {
  for (let ancestor = node.parent; ancestor; ancestor = ancestor.parent) {
    const parameters =
      ts.isFunctionLike(ancestor) ||
      ts.isClassLike(ancestor) ||
      ts.isInterfaceDeclaration(ancestor) ||
      ts.isTypeAliasDeclaration(ancestor)
        ? ancestor.typeParameters
        : undefined;
    if (parameters?.some((parameter) => parameter.name.text === name)) return true;
  }
  return false;
}

function wideTypeText(node: Node, sourceFile: SourceFile, shadowed: (name: string) => boolean): string | undefined {
  if (ts.isTypeLiteralNode(node)) {
    return node.members.length === 0 && !isIdiomaticEmptyObject(node) ? '{}' : undefined;
  }
  if (!ts.isTypeReferenceNode(node) || node.typeArguments || !ts.isIdentifier(node.typeName)) return undefined;
  const name = node.typeName.text;
  if (!WIDE_TYPE_NAMES.has(name) || shadowed(name) || isBoundTypeParameter(node, name)) return undefined;
  return name;
}

// Annotations anywhere in an overload implementation's signature, including nested type members, stay hidden from
// callers; annotations inside its body do not.
function isInOverloadImplementationSignature(typeNode: Node): boolean {
  for (let ancestor = typeNode.parent; ancestor; ancestor = ancestor.parent) {
    if (ts.isBlock(ancestor)) return false;
    if (
      ts.isFunctionDeclaration(ancestor) ||
      ts.isMethodDeclaration(ancestor) ||
      ts.isConstructorDeclaration(ancestor)
    ) {
      return isOverloadImplementation(ancestor);
    }
  }
  return false;
}

function escapeRuleOf(typeText: string): { ruleId: EscapeRule } {
  return typeText === 'any' ? { ruleId: 'explicit-any' } : { ruleId: 'unsafe-wide-type' };
}

function isMixinConstructorRestAny(node: Node, sourceFile: SourceFile): boolean {
  const arrayType = node.parent;
  if (!ts.isArrayTypeNode(arrayType) || arrayType.elementType !== node) return false;
  const parameter = arrayType.parent;
  if (!ts.isParameter(parameter) || !parameter.dotDotDotToken || parameter.type !== arrayType) return false;
  const signature = parameter.parent;
  if (!ts.isConstructorTypeNode(signature) && !ts.isConstructSignatureDeclaration(signature)) return false;
  const enclosingTypeParam = ts.findAncestor(signature, ts.isTypeParameterDeclaration);
  if (
    enclosingTypeParam?.constraint &&
    enclosingTypeParam.constraint.pos <= signature.pos &&
    signature.end <= enclosingTypeParam.constraint.end
  )
    return true;
  const returnType = signature.type;
  if (returnType && ts.isTypeReferenceNode(returnType) && ts.isIdentifier(returnType.typeName)) {
    const holder = ts.findAncestor(
      signature,
      (ancestor) => ts.isTypeAliasDeclaration(ancestor) || ts.isInterfaceDeclaration(ancestor),
    );
    if (
      holder &&
      (ts.isTypeAliasDeclaration(holder) || ts.isInterfaceDeclaration(holder)) &&
      holder.typeParameters?.some((tp) => tp.name.text === returnType.typeName.getText(sourceFile))
    )
      return true;
  }
  return false;
}

function collectEscapes(sourceFile: SourceFile): Escape[] {
  const escapes = new Map<string, Escape>();
  const shadowCache = new Map<string, boolean>();
  const shadowed = (name: string) => {
    if (!shadowCache.has(name)) shadowCache.set(name, declaresName(sourceFile, name));
    return shadowCache.get(name) ?? false;
  };
  walkNodes(sourceFile, (node) => {
    if (node.kind === ts.SyntaxKind.AnyKeyword && isMixinConstructorRestAny(node, sourceFile)) return;
    const typeText = node.kind === ts.SyntaxKind.AnyKeyword ? 'any' : wideTypeText(node, sourceFile, shadowed);
    if (typeText === undefined) return;
    const owner = ownerOf(node);
    if (!owner || isInOverloadImplementationSignature(node)) return;
    if (isAssertion(owner) && isInnerDoubleAssertion(owner)) return;
    const { ruleId } = escapeRuleOf(typeText);
    const key = `${ruleId}:${owner.pos}:${owner.end}`;
    const known = escapes.get(key);
    if (known) known.typeNodes.push(node);
    else escapes.set(key, { ruleId, owner, typeText, typeNodes: [node] });
  });
  return [...escapes.values()];
}

function isConstructorFallback(typeNode: Node): boolean {
  const { parent } = typeNode;
  if (!ts.isArrayTypeNode(parent) || !ts.isParameter(parent.parent) || !parent.parent.dotDotDotToken) return false;
  const signature = parent.parent.parent;
  if (!ts.isConstructorTypeNode(signature) || signature.type.kind !== ts.SyntaxKind.UnknownKeyword) return false;
  const conditional = signature.parent;
  return (
    ts.isConditionalTypeNode(conditional) &&
    conditional.falseType === signature &&
    ts.isConstructorTypeNode(conditional.extendsType) &&
    ts.isConstructorTypeNode(conditional.trueType) &&
    conditional.extendsType.parameters.some((parameter) => parameter.type && ts.isInferTypeNode(parameter.type))
  );
}

function isExistentialPosition(typeNode: Node): boolean {
  const { parent } = typeNode;
  if (ts.isTypeParameterDeclaration(parent)) return parent.default === typeNode;
  if (!ts.isTypeReferenceNode(parent) && !ts.isExpressionWithTypeArguments(parent)) return false;
  const name = ts.isTypeReferenceNode(parent) ? parent.typeName : parent.expression;
  return !(ts.isIdentifier(name) && CONTAINER_TYPES.has(name.text));
}

function mapsFunctionTag(node: Node): boolean {
  const conditional = node.parent;
  if (!ts.isConditionalTypeNode(conditional) || conditional.trueType !== node) return false;
  const tag = conditional.extendsType;
  return ts.isLiteralTypeNode(tag) && ts.isStringLiteral(tag.literal) && tag.literal.text === 'function';
}

function namesClassConstructor({ typeNodes }: Escape): boolean {
  return typeNodes.every((typeNode) => {
    const holder = ts.findAncestor(typeNode, (ancestor) => !ts.isTypeNode(ancestor));
    const name = holder && nameOf(holder);
    return name !== undefined && CLASS_HOLDER_NAME.test(name);
  });
}

function isGeneratedSource(sourceFile: SourceFile): boolean {
  return (
    GENERATED_HEADER.test(sourceFile.text.slice(0, GENERATED_HEADER_CHARACTERS)) || CODEGEN_MARKER.test(sourceFile.text)
  );
}

function lintDisabledLines(sourceFile: SourceFile, ruleId: EscapeRule): (line: number) => boolean {
  const { lint, biome } = LINT_RULES[ruleId];
  const lintDisabled = eslintDisabledLines(sourceFile, lint, true);
  // `// biome-ignore lint/suspicious/noExplicitAny: reason` covers the line after it.
  const biomeIgnored = new Set<number>();
  for (const match of sourceFile.text.matchAll(BIOME_IGNORE)) {
    if (biome.includes(match[1])) biomeIgnored.add(sourceFile.getLineAndCharacterOfPosition(match.index).line + 2);
  }
  return (line) => lintDisabled(line) || biomeIgnored.has(line);
}

function lineOf(sourceFile: SourceFile, node: Node): number {
  return sourceFile.getLineAndCharacterOfPosition(node.getStart(sourceFile)).line + 1;
}

function contextOf(
  escape: Escape,
  sourceFile: SourceFile,
  { disabled, exportedNames }: { disabled: (line: number) => boolean; exportedNames: ReadonlySet<string> },
): string | undefined {
  const lines = [escape.owner, ...escape.typeNodes].map((node) => lineOf(sourceFile, node));
  if (lines.some(disabled)) return ESLINT_REASON;
  if (!isPublicSurface(escape.owner, exportedNames)) return LOCAL_REASON;
  if (escape.ruleId === 'explicit-any' && escape.typeNodes.every(isExistentialPosition)) return EXISTENTIAL_REASON;
  if (escape.ruleId === 'explicit-any' && escape.typeNodes.every(isConstructorFallback))
    return CONSTRUCTOR_FALLBACK_REASON;
  if (escape.typeText === 'Function' && escape.typeNodes.every(mapsFunctionTag)) return FUNCTION_TAG_REASON;
  if (escape.typeText === 'Function' && (METADATA_API.test(sourceFile.text) || namesClassConstructor(escape))) {
    return METADATA_REASON;
  }
  return undefined;
}

function isCatchVariable(node: Node): boolean {
  return ts.isVariableDeclaration(node) && ts.isCatchClause(node.parent);
}

function escapeMessage({ ruleId, owner, typeText }: Escape): string {
  if (ruleId === 'explicit-any' && isCatchVariable(owner)) {
    return '`catch (error: any)` lets the handler read any property of a thrown value, which may not be an Error at all. Use `unknown` and narrow it, for example with `error instanceof Error`.';
  }
  if (ruleId === 'explicit-any') {
    const where = isAssertion(owner) ? 'Casting to `any`' : 'An explicit `any`';
    return `${where} turns type checking off for this value and everything it flows into, so a wrong shape fails at runtime instead of at compile time. Name the real type, or use \`unknown\` and narrow it.`;
  }
  const replacement =
    typeText === 'Function'
      ? 'a specific signature such as `(...args: unknown[]) => unknown`'
      : '`object`, `Record<string, unknown>` or the real shape';
  return `\`${typeText}\` as a type accepts almost any value, so the compiler cannot check what is passed in or read out. Use ${replacement}.`;
}

function checkTypeEscapeHatches(sourceFile: SourceFile, file: string): Finding[] {
  if (!TYPESCRIPT_FILE.test(file) || STORY_FILE.test(file)) return [];
  // A nested workspace such as a top-level `test/` package still holds tests, whatever its own layout says.
  if (testPathKind(file) ?? testPathKindInProject(sourceFile.fileName, () => file)) return [];
  if (!/\bany\b|\bFunction\b|\bObject\b|\{\s*\}/.test(sourceFile.text) || isGeneratedSource(sourceFile)) return [];
  const exportedNames = exportedLocalNames(sourceFile);
  const anyDisabled = lintDisabledLines(sourceFile, 'explicit-any');
  const wideDisabled = lintDisabledLines(sourceFile, 'unsafe-wide-type');
  return collectEscapes(sourceFile).map((escape) => {
    const position = escape.owner.getStart(sourceFile);
    const { line, character } = sourceFile.getLineAndCharacterOfPosition(position);
    const disabled = escape.ruleId === 'explicit-any' ? anyDisabled : wideDisabled;
    const contextualReason = contextOf(escape, sourceFile, { disabled, exportedNames });
    return {
      file,
      line: line + 1,
      column: character + 1,
      ruleId: escape.ruleId,
      message: escapeMessage(escape),
      ...(contextualReason && { contextualReason }),
    };
  });
}

export { checkTypeEscapeHatches };
