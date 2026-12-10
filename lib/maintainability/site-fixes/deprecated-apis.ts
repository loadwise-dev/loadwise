import ts from 'typescript';
import { walkNodes } from '../analysis/walk.js';
import { declaresName, isBufferConstruction } from '../quality/deprecated-apis.js';
import type { Expression, Node, SourceFile } from 'typescript';
import type { FixResult, SiteFixBuilder, SiteFixInput } from '../../shared/types.js';
import { hasBitFlag } from '../../shared/analysis/ast-helpers.js';

const urlModules: readonly string[] = ['url', 'node:url'];

// The call the finding starts at: its offset is the start of the `new`, the callee or the receiver.
function flaggedCall(
  { finding, node, sourceFile }: SiteFixInput & { sourceFile: SourceFile; node: Node },
  isCandidate: (candidate: Node) => candidate is ts.NewExpression | ts.CallExpression,
): ts.NewExpression | ts.CallExpression | undefined {
  if (finding.line === undefined || finding.column === undefined) return;
  const offset = sourceFile.getPositionOfLineAndCharacter(finding.line - 1, finding.column - 1);
  return ts.findAncestor(
    node,
    (candidate): candidate is ts.NewExpression | ts.CallExpression =>
      isCandidate(candidate) && candidate.getStart(sourceFile) === offset,
  );
}

// `new Buffer(5)` allocates, `new Buffer('text')` copies; which one a variable means is unknowable.
function bufferReplacement(argumentsList: readonly Expression[]): string | undefined {
  const [first, second] = argumentsList;
  if (!first || argumentsList.length > 2) return;
  if (ts.isNumericLiteral(first)) return argumentsList.length === 1 ? 'Buffer.alloc' : undefined;
  const copiesText = ts.isStringLiteral(first) || ts.isNoSubstitutionTemplateLiteral(first);
  if (copiesText || (ts.isArrayLiteralExpression(first) && second === undefined)) return 'Buffer.from';
  return;
}

function replaceBufferConstruction(input: SiteFixInput): FixResult | undefined {
  const { node, sourceFile } = input;
  if (!node || !sourceFile || declaresName(sourceFile, 'Buffer', ['buffer', 'node:buffer'])) return;
  const call = flaggedCall({ ...input, node, sourceFile }, isBufferConstruction);
  const replacement = call && bufferReplacement(call.arguments ?? []);
  if (!call || !replacement) return;
  return {
    edits: [{ start: call.getStart(sourceFile), end: call.expression.end, text: replacement }],
    note: 'A literal argument says whether the buffer is allocated or copied, so the explicit factory means the same thing.',
  };
}

// Names bound to the `url` module itself, and names bound to its `parse` export.
interface UrlBindings {
  modules: Set<string>;
  parsers: Set<string>;
  allowRequire: boolean;
}

// Simple ASCII DNS names ending in a letter-led label exclude IPv6 and alternate IPv4 spellings.
// The restricted path alphabet avoids legacy escaping, so its value can be inferred from the text.
const simpleHttpUrl = /^(https?):\/\/((?:[a-z0-9-]+\.)*[a-z][a-z0-9-]*)(:\d+)?(\/[a-zA-Z0-9._~/-]*)?$/;
const legacyHostnameLimit = 255;

function isUrlModuleRequire(node: Node): boolean {
  if (!ts.isCallExpression(node) || !ts.isIdentifier(node.expression) || node.expression.text !== 'require')
    return false;
  const [specifier] = node.arguments;
  return node.arguments.length === 1 && ts.isStringLiteralLike(specifier) && urlModules.includes(specifier.text);
}

function declaredNameNode(node: Node): Node | undefined {
  if (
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
    ts.isClassExpression(node) ||
    ts.isEnumDeclaration(node) ||
    ts.isModuleDeclaration(node)
  )
    return node.name;
  return;
}

function addUrlImport(declaration: ts.ImportDeclaration, bindings: UrlBindings): void {
  const clause = declaration.importClause;
  if (!clause || clause.isTypeOnly) return;
  if (clause.name) bindings.modules.add(clause.name.text);
  const named = clause.namedBindings;
  if (named && ts.isNamespaceImport(named)) bindings.modules.add(named.name.text);
  if (!named || !ts.isNamedImports(named)) return;
  for (const element of named.elements) {
    if (!element.isTypeOnly && (element.propertyName ?? element.name).text === 'parse')
      bindings.parsers.add(element.name.text);
  }
}

function addUrlRequire(name: ts.BindingName, bindings: UrlBindings): void {
  if (ts.isIdentifier(name)) bindings.modules.add(name.text);
  if (!ts.isObjectBindingPattern(name)) return;
  for (const element of name.elements) {
    const source = element.propertyName ?? element.name;
    if (ts.isIdentifier(element.name) && ts.isIdentifier(source) && source.text === 'parse')
      bindings.parsers.add(element.name.text);
  }
}

function outsideParentheses(node: Node): Node {
  while (ts.isParenthesizedExpression(node.parent)) node = node.parent;
  return node;
}

function isWrite(node: Node): boolean {
  const target = outsideParentheses(node);
  return ts.isAssignmentTarget(target) || ts.isDeleteExpression(target.parent);
}

function recordWrite(node: Node, written: Set<string>, parserWriteReceivers: Expression[]): void {
  if (ts.isIdentifier(node) && isWrite(node)) {
    written.add(node.text);
    return;
  }
  const access =
    ts.isElementAccessExpression(node) || (ts.isPropertyAccessExpression(node) && node.name.text === 'parse');
  if (!access || !isWrite(node)) return;
  let receiver: Expression = node.expression;
  while (ts.isParenthesizedExpression(receiver)) receiver = receiver.expression;
  parserWriteReceivers.push(receiver);
}

// A name declared a second time anywhere (a parameter or local that shadows the binding) is not
// trusted to mean the module, as there is no type checker to tell the two apart.
function urlBindingsOf(sourceFile: SourceFile): UrlBindings | undefined {
  const imported: UrlBindings = { modules: new Set(), parsers: new Set(), allowRequire: false };
  const required: UrlBindings = { modules: new Set(), parsers: new Set(), allowRequire: true };
  const requiredModuleNames = new Set<string>();
  const declarationCounts = new Map<string, number>();
  const written = new Set<string>();
  const parserWriteReceivers: Expression[] = [];
  walkNodes(sourceFile, (node) => {
    recordWrite(node, written, parserWriteReceivers);
    const name = declaredNameNode(node);
    if (name && ts.isIdentifier(name)) declarationCounts.set(name.text, (declarationCounts.get(name.text) ?? 0) + 1);
    if (ts.isImportDeclaration(node) && ts.isStringLiteral(node.moduleSpecifier)) {
      if (urlModules.includes(node.moduleSpecifier.text)) addUrlImport(node, imported);
    } else if (ts.isVariableDeclaration(node) && node.initializer && isUrlModuleRequire(node.initializer)) {
      if (ts.isIdentifier(node.name)) requiredModuleNames.add(node.name.text);
      if (hasBitFlag(node.parent.flags, ts.NodeFlags.Const)) addUrlRequire(node.name, required);
    }
  });
  if (declarationCounts.has('URL') || written.has('URL')) return;
  const allowRequire = !declarationCounts.has('require') && !written.has('require');
  // Both module specifiers can reach the same parser, including a call through a different binding.
  const writesSharedParser = parserWriteReceivers.some((receiver) =>
    ts.isIdentifier(receiver)
      ? imported.modules.has(receiver.text) || requiredModuleNames.has(receiver.text)
      : isUrlModuleRequire(receiver),
  );
  if (writesSharedParser) return;
  const trusted = (name: string): boolean => declarationCounts.get(name) === 1 && !written.has(name);
  return {
    modules: new Set([...imported.modules, ...(allowRequire ? required.modules : [])].filter(trusted)),
    parsers: new Set([...imported.parsers, ...(allowRequire ? required.parsers : [])].filter(trusted)),
    allowRequire,
  };
}

function callsUrlParse(call: ts.CallExpression, bindings: UrlBindings): boolean {
  const callee = call.expression;
  if (ts.isIdentifier(callee)) return bindings.parsers.has(callee.text);
  if (!ts.isPropertyAccessExpression(callee) || callee.name.text !== 'parse') return false;
  const receiver = callee.expression;
  return ts.isIdentifier(receiver)
    ? bindings.modules.has(receiver.text)
    : bindings.allowRequire && isUrlModuleRequire(receiver);
}

function readField(call: ts.CallExpression): string | undefined {
  const result = outsideParentheses(call);
  const read = result.parent;
  if (!ts.isPropertyAccessExpression(read) || read.expression !== result) return;
  return isWrite(read) ? undefined : read.name.text;
}

function preservesReadField(argument: Expression, field: string | undefined): boolean {
  if (!field || !ts.isStringLiteralLike(argument)) return false;
  const input = argument.text;
  const parts = simpleHttpUrl.exec(input);
  if (!parts || parts[0] !== input) return false;
  const [, scheme, hostname, port = '', pathname = '/'] = parts;
  if (hostname.length > legacyHostnameLimit || !URL.canParse(input)) return false;
  const parsed = new URL(input);
  switch (field) {
    case 'href':
      return parsed.href === `${scheme}://${hostname}${port}${pathname}`;
    case 'protocol':
      return parsed.protocol === `${scheme}:`;
    case 'host':
      return parsed.host === hostname + port;
    case 'hostname':
      return parsed.hostname === hostname;
    case 'pathname':
      return parsed.pathname === pathname;
    default:
      return false;
  }
}

function replaceUrlParse(input: SiteFixInput): FixResult | undefined {
  const { node, sourceFile } = input;
  if (!node || !sourceFile) return;
  const bindings = urlBindingsOf(sourceFile);
  if (!bindings) return;
  const call = flaggedCall(
    { ...input, node, sourceFile },
    (candidate): candidate is ts.CallExpression => ts.isCallExpression(candidate) && callsUrlParse(candidate, bindings),
  );
  if (
    !call ||
    !ts.isCallExpression(call) ||
    ts.isOptionalChain(call) ||
    call.typeArguments ||
    call.arguments.length !== 1
  )
    return;
  if (!preservesReadField(call.arguments[0], readField(call))) return;
  return {
    edits: [{ start: call.getStart(sourceFile), end: call.expression.end, text: 'new URL' }],
    requiresReview: true,
    note: 'The simple HTTP(S) URL literal produces the same value for the property being read.',
  };
}

const builders: Record<string, SiteFixBuilder> = {
  'deprecated-node-api': (input) => {
    const message = input.finding.message;
    if (message.startsWith('`new Buffer()`')) return replaceBufferConstruction(input);
    if (message.startsWith('`url.parse()`')) return replaceUrlParse(input);
    return;
  },
};

export default builders;
