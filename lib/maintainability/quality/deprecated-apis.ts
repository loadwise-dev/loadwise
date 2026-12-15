import ts from 'typescript';
import { walkNodes } from '../analysis/walk.js';
import { generatedSource } from './duplicates.js';
import { isVendoredMinified } from '../../shared/analysis/execution-context.js';
import { effectiveProperty, unwrapExpression } from '../../shared/analysis/ast-semantics.js';
import type { CallExpression, Expression, Node, SourceFile } from 'typescript';
import type { Finding } from '../../shared/types.js';

// A Node module member that is deprecated, and what to use instead.
interface DeprecatedMember {
  modules: readonly string[];
  member: string;
  message: string;
  when?: (call: CallExpression) => boolean;
  onFsPromises?: boolean;
  requiresStableBinding?: boolean;
}

// Where one module is bound in a file: names for the whole module, and names for the member itself.
interface ModuleBindings {
  namespaces: Map<string, string>;
  members: Map<string, string>;
}

const bufferName = 'Buffer';
const bufferModules: readonly string[] = ['buffer', 'node:buffer'];
const fsModules = ['fs', 'node:fs'];
const importedFsPromises = 'node:fs/promises';
const fsPromisesModules = ['fs/promises', importedFsPromises];
const cryptoModules = ['crypto', 'node:crypto'];
const deprecatedModules = new Map([
  [
    'punycode',
    'Built-in `node:punycode` is deprecated (DEP0040). Use a maintained userland package or appropriate WHATWG URL host conversion API.',
  ],
  [
    'domain',
    'Built-in `node:domain` is deprecated (DEP0032). Migrate error handling explicitly and use AsyncLocalStorage where context propagation is needed.',
  ],
]);
const deprecatedModuleLiteral = /['"`](?:node:)?(?:punycode|domain)['"`]/;

function recursiveRmdir(call: CallExpression): boolean {
  const options = unwrapExpression(call.arguments[1]);
  if (!options || !ts.isObjectLiteralExpression(options)) return false;
  const value = effectiveProperty(options, 'recursive');
  return (
    !!value &&
    value !== 'unknown' &&
    ts.isPropertyAssignment(value) &&
    unwrapExpression(value.initializer).kind === ts.SyntaxKind.TrueKeyword
  );
}

const deprecatedMembers: readonly DeprecatedMember[] = [
  {
    modules: ['url', 'node:url'],
    member: 'parse',
    message:
      '`url.parse()` is deprecated and mis-parses some hostnames, which has led to spoofing bugs. Use `new URL(input, base)` and read `hostname`, `pathname` and `searchParams` from it.',
  },
  {
    modules: ['fs', 'node:fs'],
    member: 'exists',
    message:
      '`fs.exists()` is deprecated because its callback has no error argument. Use `fs.existsSync(path)`, or `fs.promises.access(path)` when the check must not block.',
  },
  {
    modules: cryptoModules,
    member: 'createCipher',
    requiresStableBinding: true,
    message:
      '`crypto.createCipher()` was removed in Node.js 22 (DEP0106). Review key derivation and IV handling before migrating to `createCipheriv()`.',
  },
  {
    modules: cryptoModules,
    member: 'createDecipher',
    requiresStableBinding: true,
    message:
      '`crypto.createDecipher()` was removed in Node.js 22 (DEP0106). Preserve the existing data format and review key derivation and IV handling before migrating to `createDecipheriv()`.',
  },
  {
    modules: [...fsModules, ...fsPromisesModules],
    member: 'rmdir',
    onFsPromises: true,
    requiresStableBinding: true,
    when: recursiveRmdir,
    message:
      'Recursive `rmdir()` was removed in Node.js 25 (DEP0147). Use the matching `rm(..., { recursive: true })` API and choose whether missing paths should fail.',
  },
  {
    modules: fsModules,
    member: 'rmdirSync',
    requiresStableBinding: true,
    when: recursiveRmdir,
    message:
      'Recursive `rmdirSync()` was removed in Node.js 25 (DEP0147). Use `rmSync(..., { recursive: true })` and choose whether missing paths should fail.',
  },
];

const bufferMessage =
  '`new Buffer()` is deprecated (DEP0005) and can expose uninitialized memory depending on its argument. Use `Buffer.alloc(size)` for a zero-filled buffer or `Buffer.from(value)` to copy existing data.';

// A file naming none of the deprecated APIs cannot hold a finding, so it is never walked.
function mentionsWatchedName(text: string): boolean {
  return (
    text.includes(bufferName) ||
    deprecatedMembers.some(({ member }) => text.includes(member)) ||
    deprecatedModuleLiteral.test(text)
  );
}

function stringArgument(call: CallExpression): string | undefined {
  const [argument] = call.arguments;
  return call.arguments.length === 1 && ts.isStringLiteralLike(argument) ? argument.text : undefined;
}

function requiredModule(node: Node | undefined): string | undefined {
  if (!node || !ts.isCallExpression(node)) return;
  return ts.isIdentifier(node.expression) && node.expression.text === 'require' ? stringArgument(node) : undefined;
}

function requiredNamespace(node: Node | undefined): string | undefined {
  if (node && ts.isPropertyAccessExpression(node) && node.name.text === 'promises') {
    const module = requiredModule(node.expression);
    return module && fsModules.includes(module) ? importedFsPromises : undefined;
  }
  return requiredModule(node);
}

function addMemberBinding(
  original: string,
  local: string,
  module: string,
  deprecated: DeprecatedMember,
  bindings: ModuleBindings,
): void {
  if (original === deprecated.member) bindings.members.set(local, module);
  if (deprecated.onFsPromises && original === 'promises' && fsModules.includes(module))
    bindings.namespaces.set(local, importedFsPromises);
}

function importedBindings(
  declaration: ts.ImportDeclaration,
  module: string,
  deprecated: DeprecatedMember,
  bindings: ModuleBindings,
): void {
  const clause = declaration.importClause;
  if (!clause || clause.isTypeOnly) return;
  if (clause.name) bindings.namespaces.set(clause.name.text, module);
  const named = clause.namedBindings;
  if (named && ts.isNamespaceImport(named)) bindings.namespaces.set(named.name.text, module);
  if (!named || !ts.isNamedImports(named)) return;
  for (const element of named.elements) {
    if (!element.isTypeOnly)
      addMemberBinding((element.propertyName ?? element.name).text, element.name.text, module, deprecated, bindings);
  }
}

function requiredBindings(
  name: ts.BindingName,
  module: string,
  deprecated: DeprecatedMember,
  bindings: ModuleBindings,
): void {
  if (ts.isIdentifier(name)) bindings.namespaces.set(name.text, module);
  if (!ts.isObjectBindingPattern(name)) return;
  for (const element of name.elements) {
    const source = element.propertyName ?? element.name;
    if (!element.dotDotDotToken && !element.initializer && ts.isIdentifier(element.name) && ts.isIdentifier(source))
      addMemberBinding(source.text, element.name.text, module, deprecated, bindings);
  }
}

interface MemberBindings {
  deprecated: DeprecatedMember;
  bindings: ModuleBindings;
}

// What one pass learns: where each deprecated module is bound, and how often each name is declared.
interface FileBindings {
  memberBindings: MemberBindings[];
  declarationCounts: Map<string, number>;
  writtenNames: Set<string>;
  namespaceWrites: Expression[];
}

function recordWrite(node: Node, writtenNames: Set<string>, namespaceWrites: Expression[]): void {
  if (!(ts.isIdentifier(node) || ts.isPropertyAccessExpression(node) || ts.isElementAccessExpression(node))) return;
  let target: Node = node;
  while (ts.isParenthesizedExpression(target.parent)) target = target.parent;
  if (!ts.isAssignmentTarget(target) && !ts.isDeleteExpression(target.parent)) return;
  if (ts.isPropertyAccessExpression(node) || ts.isElementAccessExpression(node)) namespaceWrites.push(node.expression);
  let receiver: Node = node;
  while (ts.isPropertyAccessExpression(receiver) || ts.isElementAccessExpression(receiver)) {
    receiver = unwrapExpression(receiver.expression);
  }
  if (ts.isIdentifier(receiver)) writtenNames.add(receiver.text);
}

function usesNodeRequire({ declarationCounts, writtenNames }: FileBindings): boolean {
  return !declarationCounts.has('require') && !writtenNames.has('require');
}

function collectFileBindings(sourceFile: SourceFile): FileBindings {
  const memberBindings = deprecatedMembers.map((deprecated) => ({
    deprecated,
    bindings: { namespaces: new Map<string, string>(), members: new Map<string, string>() },
  }));
  const declarationCounts = new Map<string, number>();
  const writtenNames = new Set<string>();
  const namespaceWrites: Expression[] = [];
  const requires: { module: string; binding: ts.BindingName }[] = [];
  walkNodes(sourceFile, (node: Node) => {
    const declared = declaredIdentifier(node);
    if (declared) declarationCounts.set(declared.text, (declarationCounts.get(declared.text) ?? 0) + 1);
    recordWrite(node, writtenNames, namespaceWrites);
    if (ts.isImportDeclaration(node) && ts.isStringLiteral(node.moduleSpecifier)) {
      for (const { deprecated, bindings } of memberBindings) {
        const module = node.moduleSpecifier.text;
        if (deprecated.modules.includes(module)) importedBindings(node, module, deprecated, bindings);
      }
    } else if (ts.isVariableDeclaration(node)) {
      const moduleName = requiredNamespace(node.initializer);
      if (moduleName !== undefined) requires.push({ module: moduleName, binding: node.name });
    }
  });
  const fileBindings = { memberBindings, declarationCounts, writtenNames, namespaceWrites };
  const unshadowedRequire = usesNodeRequire(fileBindings);
  for (const { module, binding } of requires)
    for (const { deprecated, bindings } of memberBindings) {
      if (deprecated.modules.includes(module) && (!deprecated.requiresStableBinding || unshadowedRequire))
        requiredBindings(binding, module, deprecated, bindings);
    }
  return fileBindings;
}

// Without a type checker a callee cannot be traced to its binding, so a name declared a second time
// anywhere (a parameter or local that shadows the import) is not trusted to mean the import.
function withoutUnprovenBindings({ memberBindings, declarationCounts, writtenNames }: FileBindings): MemberBindings[] {
  return memberBindings.map(({ deprecated, bindings }) => {
    const trusted = (name: string) =>
      declarationCounts.get(name) === 1 && (!deprecated.requiresStableBinding || !writtenNames.has(name));
    return {
      deprecated,
      bindings: {
        namespaces: new Map([...bindings.namespaces].filter(([name]) => trusted(name))),
        members: new Map([...bindings.members].filter(([name]) => trusted(name))),
      },
    };
  });
}

function canonicalModule(module: string): string {
  return module.startsWith('node:') ? module.slice('node:'.length) : module;
}

function changedBuiltinModules(file: FileBindings, allowRequire: boolean): ReadonlySet<string> {
  if (!file.namespaceWrites.length) return new Set();
  const namespaces = new Map<string, string>();
  for (const { deprecated, bindings } of file.memberBindings) {
    if (!deprecated.requiresStableBinding) continue;
    for (const [name, module] of bindings.namespaces) {
      if (file.declarationCounts.get(name) === 1) namespaces.set(name, module);
    }
  }
  function moduleOf(expression: Expression): string | undefined {
    const receiver = unwrapExpression(expression);
    if (ts.isIdentifier(receiver)) return namespaces.get(receiver.text);
    if (ts.isPropertyAccessExpression(receiver) && receiver.name.text === 'promises') {
      const base = unwrapExpression(receiver.expression);
      const module = ts.isIdentifier(base)
        ? namespaces.get(base.text)
        : allowRequire
          ? requiredModule(base)
          : undefined;
      return module && fsModules.includes(module) ? importedFsPromises : undefined;
    }
    return allowRequire ? requiredModule(receiver) : undefined;
  }
  // A write through a trusted alias changes what a later require of either spelling can see.
  const changed = new Set<string>();
  for (const receiver of file.namespaceWrites) {
    const module = moduleOf(receiver);
    if (module) changed.add(canonicalModule(module));
  }
  return changed;
}

interface CallBindingContext {
  unshadowedRequire: boolean;
  changedModules: ReadonlySet<string>;
}

function callsMember(
  call: CallExpression,
  deprecated: DeprecatedMember,
  bindings: ModuleBindings,
  { unshadowedRequire, changedModules }: CallBindingContext,
): boolean {
  const provenModule = (module: string | undefined): module is string =>
    module !== undefined && (!deprecated.requiresStableBinding || !changedModules.has(canonicalModule(module)));
  const callee = call.expression;
  if (ts.isIdentifier(callee)) return provenModule(bindings.members.get(callee.text));
  if (!ts.isPropertyAccessExpression(callee) || callee.name.text !== deprecated.member) return false;
  const receiver = callee.expression;
  if (ts.isIdentifier(receiver)) return provenModule(bindings.namespaces.get(receiver.text));
  if (deprecated.onFsPromises && ts.isPropertyAccessExpression(receiver) && receiver.name.text === 'promises') {
    const base = receiver.expression;
    const module = ts.isIdentifier(base)
      ? bindings.namespaces.get(base.text)
      : unshadowedRequire
        ? requiredModule(base)
        : undefined;
    return provenModule(module) && fsModules.includes(module) && provenModule(importedFsPromises);
  }
  const moduleName = unshadowedRequire || !deprecated.requiresStableBinding ? requiredModule(receiver) : undefined;
  return provenModule(moduleName) && deprecated.modules.includes(moduleName);
}

function declaredIdentifier(node: Node): ts.Identifier | undefined {
  const named =
    ts.isImportSpecifier(node) ||
    ts.isImportClause(node) ||
    ts.isNamespaceImport(node) ||
    ts.isImportEqualsDeclaration(node) ||
    ts.isVariableDeclaration(node) ||
    ts.isParameter(node) ||
    ts.isBindingElement(node) ||
    ts.isFunctionDeclaration(node) ||
    ts.isFunctionExpression(node) ||
    ts.isClassDeclaration(node) ||
    ts.isClassExpression(node);
  return named && node.name && ts.isIdentifier(node.name) ? node.name : undefined;
}

// Whether a file declares `name` itself, so a use of it is not the global. Importing `Buffer` or
// `URL` from the Node module that defines it still names the same class.
function declaresName(sourceFile: SourceFile, name: string, definingModules: readonly string[]): boolean {
  let declared = false;
  walkNodes(sourceFile, (node: Node) => {
    if (declared) return;
    if (declaredIdentifier(node)?.text !== name) return;
    const importDeclaration = ts.findAncestor(node, ts.isImportDeclaration);
    const fromDefiningModule =
      importDeclaration !== undefined &&
      ts.isStringLiteral(importDeclaration.moduleSpecifier) &&
      definingModules.includes(importDeclaration.moduleSpecifier.text);
    if (!fromDefiningModule) declared = true;
  });
  return declared;
}

function isBufferConstruction(node: Node): node is ts.NewExpression | CallExpression {
  return (
    (ts.isNewExpression(node) || ts.isCallExpression(node)) &&
    ts.isIdentifier(node.expression) &&
    node.expression.text === bufferName
  );
}

function findingAt(sourceFile: SourceFile, file: string, node: Node, message: string): Finding {
  const position = sourceFile.getLineAndCharacterOfPosition(node.getStart(sourceFile));
  return { file, line: position.line + 1, column: position.character + 1, ruleId: 'deprecated-node-api', message };
}

function onlyTypeBindings(elements: readonly (ts.ImportSpecifier | ts.ExportSpecifier)[]): boolean {
  return elements.length > 0 && elements.every(({ isTypeOnly }) => isTypeOnly);
}

function runtimeModuleName(node: Node, unshadowedRequire: boolean): string | undefined {
  if (ts.isImportDeclaration(node)) {
    const clause = node.importClause;
    const named = clause?.namedBindings;
    if (clause?.isTypeOnly || (!clause?.name && named && ts.isNamedImports(named) && onlyTypeBindings(named.elements)))
      return;
    if (ts.isStringLiteral(node.moduleSpecifier)) return node.moduleSpecifier.text;
  }
  if (ts.isExportDeclaration(node)) {
    const named = node.exportClause;
    if (node.isTypeOnly || (named && ts.isNamedExports(named) && onlyTypeBindings(named.elements))) return;
    if (node.moduleSpecifier && ts.isStringLiteral(node.moduleSpecifier)) return node.moduleSpecifier.text;
  }
  if (!ts.isCallExpression(node)) return;
  if (node.expression.kind === ts.SyntaxKind.ImportKeyword) {
    const [module] = node.arguments;
    if (module && ts.isStringLiteralLike(module)) return module.text;
  }
  return unshadowedRequire ? requiredModule(node) : undefined;
}

function checkDeprecatedApis(sourceFile: SourceFile, file: string): Finding[] {
  if (sourceFile.isDeclarationFile || generatedSource(sourceFile, file) || isVendoredMinified(file)) return [];
  if (!mentionsWatchedName(sourceFile.text)) return [];
  const bufferShadowed = sourceFile.text.includes(bufferName) && declaresName(sourceFile, bufferName, bufferModules);
  const bindings = collectFileBindings(sourceFile);
  const memberBindings = withoutUnprovenBindings(bindings);
  const unshadowedRequire = usesNodeRequire(bindings);
  const context = { unshadowedRequire, changedModules: changedBuiltinModules(bindings, unshadowedRequire) };
  const findings: Finding[] = [];
  walkNodes(sourceFile, (node: Node) => {
    if (!bufferShadowed && isBufferConstruction(node)) findings.push(findingAt(sourceFile, file, node, bufferMessage));
    const module = runtimeModuleName(node, unshadowedRequire);
    const moduleMessage = module && deprecatedModules.get(canonicalModule(module));
    if (moduleMessage) findings.push(findingAt(sourceFile, file, node, moduleMessage));
    if (!ts.isCallExpression(node)) return;
    for (const { deprecated, bindings } of memberBindings) {
      if (callsMember(node, deprecated, bindings, context) && (!deprecated.when || deprecated.when(node)))
        findings.push(findingAt(sourceFile, file, node, deprecated.message));
    }
  });
  return findings;
}

export { checkDeprecatedApis, declaresName, isBufferConstruction };
