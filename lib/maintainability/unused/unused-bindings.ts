import ts from 'typescript';
import { searchNodes, walkNodes } from '../analysis/walk.js';
import { jsxFactoryNames } from '../analysis/jsx-factories.js';
import type { WalkStep } from '../types/walk.js';
import { hasModifier } from '../quality/modifiers.js';
import { generatedSource } from '../quality/duplicates.js';
import { bindingNames } from './module-usage-dynamic.js';
import { isVendoredMinified } from '../../shared/analysis/execution-context.js';
import {
  NO_UNUSED_RULES,
  eslintDisabledLines,
  isBundledLibrary,
  isVendoredOrSamplePath,
} from '../analysis/source-exclusions.js';
import type {
  CompilerOptions,
  FunctionDeclaration,
  Identifier,
  Node,
  SourceFile,
  VariableDeclaration,
} from 'typescript';
import type { Finding } from '../../shared/types.js';

// One name an import declaration brings into the file; `anchor` is the node a fix removes.
interface ImportBinding {
  name: string;
  // The local name the import declares.
  identifier: Identifier;
  anchor: Node;
  declaration: ts.ImportDeclaration;
}

// What one pass over the tree learns. Counting every identifier of a name, whatever it refers to,
// can only over-count uses, so a name seen once is certainly unused. A name seen more often is
// unused only when every other occurrence provably names something else.
interface FileFacts {
  identifiers: Map<string, Identifier[]>;
  variableDeclarations: VariableDeclaration[];
  functionDeclarations: FunctionDeclaration[];
  hasJsx: boolean;
  hasJsxFragment: boolean;
  hasDynamicScope: boolean;
  // Every `/** */` block joined, so a name is searched for in one string instead of per binding.
  jsDocText: string;
}

function jsDocBlocksOf(text: string): string {
  if (!text.includes('/**')) return '';
  return Array.from(text.matchAll(/\/\*\*[\s\S]*?\*\//g), (block) => block[0]).join('\n');
}

function gatherFacts(sourceFile: SourceFile): FileFacts {
  const facts: FileFacts = {
    identifiers: new Map(),
    variableDeclarations: [],
    functionDeclarations: [],
    hasJsx: false,
    hasJsxFragment: false,
    hasDynamicScope: false,
    jsDocText: jsDocBlocksOf(sourceFile.text),
  };
  walkNodes(sourceFile, (node: Node) => {
    if (ts.isIdentifier(node)) {
      const occurrences = facts.identifiers.get(node.text);
      if (occurrences) occurrences.push(node);
      else facts.identifiers.set(node.text, [node]);
      // Direct eval and `with` can read any local by name.
      if (node.text === 'eval') facts.hasDynamicScope = true;
    } else if (ts.isVariableDeclaration(node)) facts.variableDeclarations.push(node);
    else if (ts.isFunctionDeclaration(node)) facts.functionDeclarations.push(node);
    else if (ts.isJsxFragment(node)) {
      facts.hasJsx = true;
      facts.hasJsxFragment = true;
    } else if (ts.isJsxElement(node) || ts.isJsxSelfClosingElement(node)) facts.hasJsx = true;
    else if (ts.isWithStatement(node)) facts.hasDynamicScope = true;
  });
  return facts;
}

// Every finding of a file asks for the same facts, so one pass serves them all.
const factsBySourceFile = new WeakMap<SourceFile, FileFacts>();

function factsOf(sourceFile: SourceFile): FileFacts {
  const cached = factsBySourceFile.get(sourceFile);
  if (cached) return cached;
  const facts = gatherFacts(sourceFile);
  factsBySourceFile.set(sourceFile, facts);
  return facts;
}

function occurrencesOf(facts: FileFacts, name: string): readonly Identifier[] {
  return facts.identifiers.get(name) ?? [];
}

// `order.total`, `{ total: 1 }`, `{ total: sum } = order`, `Ns.Total`, `<Row total={1} />` and member names name a
// property, never a binding in scope.
function namesMember(identifier: Identifier): boolean {
  const parent = identifier.parent;
  if (ts.isPropertyAccessExpression(parent)) return parent.name === identifier;
  if (ts.isQualifiedName(parent)) return parent.right === identifier;
  if (ts.isBindingElement(parent)) return parent.propertyName === identifier;
  if (ts.isJsxAttribute(parent)) return parent.name === identifier;
  return (
    (ts.isPropertyAssignment(parent) ||
      ts.isMethodDeclaration(parent) ||
      ts.isPropertyDeclaration(parent) ||
      ts.isPropertySignature(parent) ||
      ts.isMethodSignature(parent) ||
      ts.isGetAccessorDeclaration(parent) ||
      ts.isSetAccessorDeclaration(parent) ||
      ts.isEnumMember(parent)) &&
    parent.name === identifier
  );
}

// The name a parameter, variable, function or class declaration introduces.
function declaresBinding(identifier: Identifier): boolean {
  const parent = identifier.parent;
  return (
    (ts.isParameter(parent) ||
      ts.isVariableDeclaration(parent) ||
      ts.isBindingElement(parent) ||
      ts.isFunctionDeclaration(parent) ||
      ts.isFunctionExpression(parent) ||
      ts.isClassDeclaration(parent) ||
      ts.isClassExpression(parent)) &&
    parent.name === identifier
  );
}

function bindsName(name: ts.BindingName, text: string): boolean {
  return bindingNames(name).some((binding) => binding.text === text);
}

function statementDeclares(statement: ts.Statement, text: string): boolean {
  if (ts.isVariableStatement(statement))
    return statement.declarationList.declarations.some((declaration) => bindsName(declaration.name, text));
  return (
    (ts.isFunctionDeclaration(statement) || ts.isClassDeclaration(statement) || ts.isEnumDeclaration(statement)) &&
    statement.name?.text === text
  );
}

// Decorators and computed member names run outside the function, so its parameters reach only the
// body and parameter initializers. `via` is the child the climb came from, `viaChild` the one below it.
function insideParameterScope(scope: ts.SignatureDeclaration, via: Node, viaChild: Node): boolean {
  if (scope.type && via === scope.type) return true;
  if ('body' in scope && via === scope.body) return true;
  return ts.isParameter(via) && !ts.isDecorator(viaChild);
}

// The names a `var` declares anywhere in a function body, outside nested functions and class static
// blocks, since each binds its name for the whole body.
const hoistedVarsByBody = new WeakMap<Node, Set<string>>();

function hoistedVarNames(body: Node): Set<string> {
  const cached = hoistedVarsByBody.get(body);
  if (cached) return cached;
  const names = new Set<string>();
  // An explicit stack, since a body can hold an operator chain thousands deep.
  searchNodes(body, (node): WalkStep => {
    if (ts.isFunctionLike(node) || ts.isClassStaticBlockDeclaration(node)) return 'skip-children';
    if (ts.isVariableDeclarationList(node) && !(node.flags & ts.NodeFlags.BlockScoped)) {
      for (const declaration of node.declarations)
        for (const binding of bindingNames(declaration.name)) names.add(binding.text);
    }
    return undefined;
  });
  hoistedVarsByBody.set(body, names);
  return names;
}

// Whether this node, below the module scope, declares `text` for the code it contains. Unknown
// scopes answer no, which keeps the import counted as used. Parameter initializers run before the
// body, so a body `var` hides the import only from the body.
function scopeDeclares(scope: Node, text: string, via: Node, viaChild: Node): boolean {
  if (ts.isFunctionLike(scope)) {
    if (!insideParameterScope(scope, via, viaChild)) return false;
    if (ts.isFunctionExpression(scope) && scope.name?.text === text) return true;
    if ('body' in scope && scope.body && via === scope.body && hoistedVarNames(scope.body).has(text)) return true;
    return scope.parameters.some((parameter) => bindsName(parameter.name, text));
  }
  if (ts.isClassStaticBlockDeclaration(scope)) return hoistedVarNames(scope.body).has(text);
  if (ts.isClassExpression(scope)) return scope.name?.text === text;
  if (ts.isCatchClause(scope))
    return scope.variableDeclaration !== undefined && bindsName(scope.variableDeclaration.name, text);
  if (ts.isForStatement(scope) || ts.isForInStatement(scope) || ts.isForOfStatement(scope)) {
    const initializer = scope.initializer;
    return (
      initializer !== undefined &&
      ts.isVariableDeclarationList(initializer) &&
      initializer.declarations.some((declaration) => bindsName(declaration.name, text))
    );
  }
  if (ts.isBlock(scope)) return scope.statements.some((statement) => statementDeclares(statement, text));
  if (ts.isCaseBlock(scope))
    return scope.clauses.some((clause) => clause.statements.some((statement) => statementDeclares(statement, text)));
  return false;
}

function shadowedLocally(reference: Identifier): boolean {
  let viaChild: Node = reference;
  let via: Node = reference;
  for (let scope: Node = reference.parent; !ts.isSourceFile(scope); scope = scope.parent) {
    if (scopeDeclares(scope, reference.text, via, viaChild)) return true;
    viaChild = via;
    via = scope;
  }
  return false;
}

function infersName(node: Node, name: string): boolean {
  if (ts.isInferTypeNode(node)) return node.typeParameter.name.text === name;
  if (ts.isConditionalTypeNode(node)) return false;
  return ts.forEachChild(node, (child) => infersName(child, name)) ?? false;
}

function shadowedTypeReference(identifier: Identifier): boolean {
  if (!ts.isTypeReferenceNode(identifier.parent)) return false;
  for (let child: Node = identifier; child.parent; child = child.parent) {
    const scope = child.parent;
    if (
      ts.isMappedTypeNode(scope) &&
      scope.typeParameter !== child &&
      scope.typeParameter.name.text === identifier.text
    )
      return true;
    if (ts.isConditionalTypeNode(scope) && scope.trueType === child && infersName(scope.extendsType, identifier.text))
      return true;
  }
  return Boolean(
    ts.findAncestor(identifier.parent, (scope) => {
      if (
        !ts.isFunctionLike(scope) &&
        !ts.isClassLike(scope) &&
        !ts.isTypeAliasDeclaration(scope) &&
        !ts.isInterfaceDeclaration(scope)
      )
        return false;
      return scope.typeParameters?.some((parameter) => parameter.name.text === identifier.text) ?? false;
    }),
  );
}

// Value parameters do not hide type references. Generic parameters do.
function readsImport(occurrence: Identifier): boolean {
  if (namesMember(occurrence) || declaresBinding(occurrence)) return false;
  const parent = occurrence.parent;
  if (ts.isTypeParameterDeclaration(parent) && parent.name === occurrence) return false;
  if (shadowedTypeReference(occurrence)) return false;
  if (ts.isImportSpecifier(parent) && parent.propertyName === occurrence) return false;
  if (ts.isExportSpecifier(parent))
    return !parent.parent.parent.moduleSpecifier && (parent.propertyName ?? parent.name) === occurrence;
  if (ts.isLabeledStatement(parent) || ts.isBreakStatement(parent) || ts.isContinueStatement(parent)) return false;
  const type = ts.findAncestor(occurrence, ts.isTypeNode);
  return (!!type && !ts.isTypeQueryNode(type)) || !shadowedLocally(occurrence);
}

function escapeForPattern(name: string): string {
  return name.replaceAll(/[$\\^.*+?()[\]{}|]/g, String.raw`\$&`);
}

// A JavaScript file can use a name from a JSDoc type, `{@link}` or `@see`, which no identifier shows.
function mentionedInJsDoc(facts: FileFacts, name: string): boolean {
  if (!facts.jsDocText) return false;
  return new RegExp('(?<![\\w$])' + escapeForPattern(name) + '(?![\\w$])').test(facts.jsDocText);
}

function importBindingsOf(declaration: ts.ImportDeclaration): ImportBinding[] {
  const clause = declaration.importClause;
  if (!clause) return [];
  const bindings: ImportBinding[] = [];
  if (clause.name) bindings.push({ name: clause.name.text, identifier: clause.name, anchor: clause.name, declaration });
  const named = clause.namedBindings;
  if (named && ts.isNamespaceImport(named))
    bindings.push({ name: named.name.text, identifier: named.name, anchor: named, declaration });
  if (named && ts.isNamedImports(named)) {
    for (const element of named.elements)
      bindings.push({ name: element.name.text, identifier: element.name, anchor: element, declaration });
  }
  return bindings;
}

function skippedSource(sourceFile: SourceFile, file: string): boolean {
  return (
    Boolean(generatedSource(sourceFile, file)) ||
    isVendoredMinified(file) ||
    isVendoredOrSamplePath(file) ||
    isBundledLibrary(sourceFile)
  );
}

// Imports whose local name is referenced nowhere in the file. Only top-level imports count, so
// `declare module` blocks are left alone. Direct eval and `with` can read an import by name, so a file
// using either reports none.
function unusedImportBindings(sourceFile: SourceFile, options: CompilerOptions): ImportBinding[] {
  const known = factsOf(sourceFile);
  if (known.hasDynamicScope) return [];
  const keptByJsx = known.hasJsx ? jsxFactoryNames(sourceFile, options, known.hasJsxFragment) : undefined;
  const unused: ImportBinding[] = [];
  for (const statement of sourceFile.statements) {
    if (!ts.isImportDeclaration(statement)) continue;
    for (const binding of importBindingsOf(statement)) {
      if (keptByJsx?.has(binding.name)) continue;
      const read = occurrencesOf(known, binding.name).some(
        (occurrence) => occurrence !== binding.identifier && readsImport(occurrence),
      );
      if (read) continue;
      if (mentionedInJsDoc(known, binding.name)) continue;
      unused.push(binding);
    }
  }
  return unused;
}

function isAmbient(statement: Node): boolean {
  return Boolean(ts.findAncestor(statement, (candidate) => hasModifier(candidate, ts.SyntaxKind.DeclareKeyword)));
}

function hasModuleScope(sourceFile: SourceFile): boolean {
  return ts.isExternalModule(sourceFile) || /\.[cm][jt]s$/i.test(sourceFile.fileName);
}

// The declared name when this is a plain local nothing outside the file can read.
function reportableLocalName(declaration: VariableDeclaration, sourceFile: SourceFile): Identifier | undefined {
  const list = declaration.parent;
  const name = declaration.name;
  if (!ts.isIdentifier(name) || name.text.startsWith('_')) return;
  if (!ts.isVariableDeclarationList(list) || list.flags & ts.NodeFlags.Using) return;
  const statement = list.parent;
  if (!ts.isVariableStatement(statement) || isAmbient(statement)) return;
  if (hasModifier(statement, ts.SyntaxKind.ExportKeyword)) return;
  // A script's top-level variables are globals other files may read; a module's are private.
  if (statement.parent === sourceFile && !hasModuleScope(sourceFile)) return;
  return name;
}

function locationOf(sourceFile: SourceFile, file: string, node: Node): Pick<Finding, 'file' | 'line' | 'column'> {
  const position = sourceFile.getLineAndCharacterOfPosition(node.getStart(sourceFile));
  return { file, line: position.line + 1, column: position.character + 1 };
}

function unusedLocalFindings(sourceFile: SourceFile, file: string, facts: FileFacts): Finding[] {
  if (facts.hasDynamicScope) return [];
  const findings: Finding[] = [];
  for (const declaration of facts.variableDeclarations) {
    const identifier = reportableLocalName(declaration, sourceFile);
    if (!identifier) continue;
    // Without scope analysis, any other occurrence that is not a property name may read this local.
    const read = occurrencesOf(facts, identifier.text).some(
      (occurrence) => occurrence !== identifier && !namesMember(occurrence),
    );
    if (read) continue;
    const name = identifier.text;
    if (mentionedInJsDoc(facts, name)) continue;
    findings.push({
      ...locationOf(sourceFile, file, identifier),
      ruleId: 'unused-local-variable',
      message: `'${name}' is declared but never read. Delete it, or prefix it with an underscore if the value is kept on purpose. If the initializer has side effects, keep the expression and drop only the name.`,
    });
  }
  return findings;
}

function isPrivateFunction(declaration: FunctionDeclaration, sourceFile: SourceFile): boolean {
  if (!declaration.body || isAmbient(declaration) || hasModifier(declaration, ts.SyntaxKind.ExportKeyword))
    return false;
  const scope = declaration.parent;
  if (scope === sourceFile) return hasModuleScope(sourceFile);
  // Block-level function declarations have special hoisting behavior in sloppy scripts.
  return ts.isBlock(scope) && ts.isFunctionLike(scope.parent);
}

function unusedFunctionFindings(sourceFile: SourceFile, file: string, options: CompilerOptions): Finding[] {
  const facts = factsOf(sourceFile);
  if (facts.hasDynamicScope || !facts.functionDeclarations.length) return [];
  const jsxFactories = facts.hasJsx ? jsxFactoryNames(sourceFile, options, facts.hasJsxFragment) : undefined;
  const findings: Finding[] = [];
  for (const declaration of facts.functionDeclarations) {
    const name = declaration.name;
    if (!name || name.text.startsWith('_')) continue;
    if (occurrencesOf(facts, name.text).some((occurrence) => occurrence !== name && !namesMember(occurrence))) continue;
    if (
      jsxFactories?.has(name.text) ||
      mentionedInJsDoc(facts, name.text) ||
      !isPrivateFunction(declaration, sourceFile)
    )
      continue;
    findings.push({
      ...locationOf(sourceFile, file, name),
      ruleId: 'unused-local-function',
      message: `'${name.text}' is a local function with no references. Remove the declaration if it is not needed.`,
    });
  }
  return findings;
}

function unusedImportFindings(sourceFile: SourceFile, file: string, options: CompilerOptions): Finding[] {
  return unusedImportBindings(sourceFile, options).map((binding) => ({
    ...locationOf(sourceFile, file, binding.anchor),
    ruleId: 'unused-import',
    message: `'${binding.name}' is imported but never used. Remove it so readers and bundlers do not have to wonder why it is there.`,
  }));
}

// TypeScript reports unused bindings itself under `noUnusedLocals`, so reporting them here would
// duplicate its diagnostics.
function checkUnusedBindings(sourceFile: SourceFile, file: string, options: CompilerOptions): Finding[] {
  if (options.noUnusedLocals === true || sourceFile.isDeclarationFile || skippedSource(sourceFile, file)) return [];
  const isDisabled = eslintDisabledLines(sourceFile, NO_UNUSED_RULES);
  return [
    ...unusedImportFindings(sourceFile, file, options),
    ...unusedLocalFindings(sourceFile, file, factsOf(sourceFile)),
    ...unusedFunctionFindings(sourceFile, file, options),
  ].filter((finding) => finding.line === undefined || !isDisabled(finding.line));
}

export { checkUnusedBindings, importBindingsOf, unusedImportBindings };
