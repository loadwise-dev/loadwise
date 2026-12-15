// upload-client-filename beyond multer: busboy, formidable, @fastify/multipart, h3, express-fileupload,
// Web `File` and AdonisJS uploads written to disk under the name the client sent.
import { syntaxKindSet, ts } from '../../shared/analysis/compiler.js';
import { strip, nameText, constantDeclaration, propertyValue } from './shared.js';
import { message, preservingMethods, ruleId } from './upload-filename.js';
import { uncontainedPathTrace } from './path-traversal.js';
import {
  aliasInitializer,
  basenameArgument,
  callbackUses,
  nameBeforeSuffix,
  namedCallback,
} from './upload-name-values.js';
import type {
  BindingElement,
  CallExpression,
  Expression,
  FunctionLikeDeclaration,
  ImportDeclaration,
  NewExpression,
  Node,
  ParameterDeclaration,
  SourceFile,
  TemplateExpression,
  VariableDeclaration,
} from 'typescript';
import type { SecurityRuleContext } from '../../shared/types.js';
import { hasBitFlag } from '../../shared/analysis/ast-helpers.js';

interface NameField {
  field: string;
  packages: readonly string[];
  typeNames: readonly string[];
}

const fileUploadPackages = ['express-fileupload', '@types/express-fileupload'];
// Upload objects, recognised by their declaring package, and the property holding the client's
// file name. h3 2.x types its parts as an anonymous object (`__type`). The Web `File` comes from the
// DOM lib, @types/node or undici.
const typedNameFields: readonly NameField[] = [
  { field: 'filename', packages: ['busboy', '@types/busboy'], typeNames: ['FileInfo'] },
  { field: 'filename', packages: ['@fastify/multipart'], typeNames: ['MultipartFile', 'SavedMultipartFile'] },
  { field: 'filename', packages: ['h3'], typeNames: ['MultiPartData', '__type'] },
  { field: 'name', packages: fileUploadPackages, typeNames: ['UploadedFile'] },
  { field: 'originalFilename', packages: ['formidable', '@types/formidable'], typeNames: ['File', 'Part'] },
  { field: 'clientName', packages: ['@adonisjs/bodyparser'], typeNames: ['MultipartFile'] },
  { field: 'name', packages: ['typescript', '@types/node', 'undici-types'], typeNames: ['File'] },
];
const fileFields = new Set(typedNameFields.map((entry) => entry.field));
const fsModules = new Set(['fs', 'fs/promises', 'fs-extra', 'graceful-fs']);
// The argument holding the destination path of each fs write; the Sync forms share the name.
const destinationIndex = new Map([
  ['createWriteStream', 0],
  ['writeFile', 0],
  ['outputFile', 0],
  ['rename', 1],
  ['copyFile', 1],
  ['copy', 1],
  ['move', 1],
]);
const pathJoiners = new Set(['join', 'resolve']);
const listenerMethods = new Set(['on', 'once', 'addListener']);
const formidableFactories = new Set(['default', 'formidable', 'IncomingForm', 'Formidable']);
const adonisMoves = new Set(['move', 'moveToDisk']);
const separator = /[/\\]$/;
const anySeparator = /[/\\]/;
const fallbackOperators = syntaxKindSet(() => [ts.SyntaxKind.QuestionQuestionToken, ts.SyntaxKind.BarBarToken]);
const maxDepth = 4;

function parameterIndex(parameter: ParameterDeclaration): number {
  return parameter.parent.parameters.indexOf(parameter);
}

// The call a callback is passed to as argument `index`, seen through parentheses.
function callTaking(callback: Node, index: number): CallExpression | undefined {
  let argument = callback;
  while (ts.isParenthesizedExpression(argument.parent)) argument = argument.parent;
  const call = argument.parent;
  return call && ts.isCallExpression(call) && call.arguments[index] === argument ? call : undefined;
}

// The busboy release a `file` listener parameter belongs to: busboy 1.x passes an info object
// third, and the 0.x `new Busboy()` passes the file name itself. The listener may be written inline
// or declared apart and passed by name.
function busboyListenerVersion(parameter: ParameterDeclaration, context: SecurityRuleContext) {
  if (parameterIndex(parameter) !== 2) return;
  for (const use of callbackUses(parameter.parent, context.checker)) {
    const version = listenerVersion(callTaking(use, 1), context);
    if (version) return version;
  }
}

function listenerVersion(listen: CallExpression | undefined, context: SecurityRuleContext) {
  const callee = listen && strip(listen.expression);
  if (!callee || !ts.isPropertyAccessExpression(callee) || !listenerMethods.has(callee.name.text)) return;
  const event = strip(listen.arguments[0]);
  if (!event || !ts.isStringLiteralLike(event) || event.text !== 'file') return;
  let receiver: Expression | undefined = strip(callee.expression);
  if (ts.isIdentifier(receiver)) receiver = strip(constantDeclaration(receiver, context.checker)?.initializer);
  if (!receiver || (!ts.isCallExpression(receiver) && !ts.isNewExpression(receiver))) return;
  if (context.libraryCall(receiver)?.module !== 'busboy') return;
  return ts.isNewExpression(receiver) ? 'name' : 'info';
}

// The `part` parameter of formidable's `filename(name, ext, part, form)` option, written inline or
// declared apart and passed by name.
function isFormidablePart(parameter: ParameterDeclaration, context: SecurityRuleContext): boolean {
  if (parameterIndex(parameter) !== 2) return false;
  return callbackUses(parameter.parent, context.checker).some((use) => {
    const factory = formidableRenameFactory(use);
    return factory !== undefined && isFormidableFactory(factory, context);
  });
}

function formidableRenameFactory(use: Node): CallExpression | NewExpression | undefined {
  let value = use;
  while (ts.isParenthesizedExpression(value.parent)) value = value.parent;
  const property = ts.isMethodDeclaration(use) ? use : value.parent;
  if (
    !property ||
    (!ts.isMethodDeclaration(property) &&
      !ts.isPropertyAssignment(property) &&
      !ts.isShorthandPropertyAssignment(property))
  )
    return;
  if (nameText(property.name) !== 'filename') return;
  const options = property.parent;
  const factory = options && ts.isObjectLiteralExpression(options) ? options.parent : undefined;
  if (!factory || (!ts.isCallExpression(factory) && !ts.isNewExpression(factory))) return;
  return factory.arguments?.[0] === options ? factory : undefined;
}

function isFormidableFactory(factory: CallExpression | NewExpression, context: SecurityRuleContext): boolean {
  const library = context.libraryCall(factory);
  if (library?.module !== 'formidable') return false;
  return formidableFactories.has(library.method ?? library.exported ?? '') || library.exported === '*';
}

function declarationOf(identifier: Expression, context: SecurityRuleContext): Node | undefined {
  return context.checker.getSymbolAtLocation(identifier)?.valueDeclaration;
}

function isTypedNameContainer(container: Node, field: string, context: SecurityRuleContext): boolean {
  return typedNameFields.some(
    (entry) => entry.field === field && context.isPackageType(container, entry.packages, entry.typeNames),
  );
}

// True when `container.field` holds the client's file name: an upload object typed by its package,
// busboy's listener info, or the `part` given to formidable's rename option.
function isNameContainer(container: Expression, field: string, context: SecurityRuleContext): boolean {
  if (!fileFields.has(field)) return false;
  const inner = strip(container);
  const declaration = ts.isIdentifier(inner) ? declarationOf(inner, context) : undefined;
  if (declaration && ts.isParameter(declaration) && ts.isIdentifier(declaration.name)) {
    if (field === 'filename' && busboyListenerVersion(declaration, context) === 'info') return true;
    if (field === 'originalFilename' && isFormidablePart(declaration, context)) return true;
  }
  return isTypedNameContainer(container, field, context);
}

// `{ filename }` taken from a name container, in a parameter or a const declaration.
function isNameBinding(element: BindingElement, context: SecurityRuleContext): boolean {
  if (element.dotDotDotToken) return false;
  const key = nameText(element.propertyName ?? element.name);
  const owner = element.parent.parent;
  if (!key || !ts.isObjectBindingPattern(element.parent)) return false;
  if (ts.isParameter(owner))
    return (
      (key === 'filename' && busboyListenerVersion(owner, context) === 'info') ||
      (key === 'originalFilename' && isFormidablePart(owner, context)) ||
      isTypedNameContainer(owner.type ?? owner.name, key, context)
    );
  if (!ts.isVariableDeclaration(owner) || !owner.initializer || !hasBitFlag(owner.parent.flags, ts.NodeFlags.Const))
    return false;
  return isNameContainer(owner.initializer, key, context);
}

// True when `expression` is the client's file name, possibly re-cased or with characters replaced.
function isClientName(expression: Expression | undefined, context: SecurityRuleContext, depth = 0): boolean {
  const node = strip(expression);
  if (!node || depth > maxDepth) return false;
  const next = (child: Expression | undefined) => isClientName(child, context, depth + 1);
  if (ts.isPropertyAccessExpression(node)) return isNameContainer(node.expression, node.name.text, context);
  if (ts.isIdentifier(node)) {
    const declaration = declarationOf(node, context);
    if (!declaration) return false;
    if (ts.isBindingElement(declaration)) return isNameBinding(declaration, context);
    if (ts.isParameter(declaration)) return busboyListenerVersion(declaration, context) === 'name';
    return next(aliasInitializer(node, context.checker));
  }
  if (ts.isCallExpression(node)) {
    const name = basenameArgument(node, context);
    if (name) return next(name);
    const callee = node.expression;
    return ts.isPropertyAccessExpression(callee) && preservingMethods.has(callee.name.text) && next(callee.expression);
  }
  // `part.originalFilename ?? 'upload'`: the fallback only applies when the client sent no name.
  if (ts.isBinaryExpression(node) && fallbackOperators.has(node.operatorToken.kind)) return next(node.left);
  const named = nameBeforeSuffix(node);
  return named !== undefined && next(named);
}

function endsWithSeparator(node: Expression): boolean {
  const value = strip(node);
  if (ts.isStringLiteralLike(value)) return separator.test(value.text);
  if (ts.isTemplateExpression(value)) return separator.test(value.templateSpans.at(-1)?.literal.text ?? '');
  if (ts.isBinaryExpression(value) && value.operatorToken.kind === ts.SyntaxKind.PlusToken)
    return endsWithSeparator(value.right);
  return false;
}

// The last segment of a destination path: the whole value, the last `path.join` argument, or what
// follows the final separator of a template or concatenation.
function storedName(path: Expression | undefined, context: SecurityRuleContext, depth = 0): Expression | undefined {
  const node = strip(path);
  if (!node || depth > maxDepth) return;
  if (ts.isIdentifier(node)) {
    const initializer = aliasInitializer(node, context.checker);
    return initializer ? (storedName(initializer, context, depth + 1) ?? node) : node;
  }
  if (ts.isCallExpression(node)) {
    const library = context.libraryCall(node);
    if (library?.module !== 'path' || !pathJoiners.has(library.method ?? library.exported ?? '')) return node;
    const last = node.arguments.at(-1);
    return last && !ts.isSpreadElement(last) ? storedName(last, context, depth + 1) : undefined;
  }
  if (ts.isTemplateExpression(node)) return templateStoredName(node);
  if (ts.isBinaryExpression(node) && node.operatorToken.kind === ts.SyntaxKind.PlusToken) {
    if (endsWithSeparator(node.left)) return node.right;
    return isConstantSuffix(node.right) ? storedName(node.left, context, depth + 1) : undefined;
  }
  return node;
}

// The value after the final separator of a template. A constant suffix such as `.txt` after it keeps
// that value as the stored name.
function templateStoredName(node: TemplateExpression): Expression | undefined {
  const spans = node.templateSpans;
  const last = spans.at(-1);
  if (!last || anySeparator.test(last.literal.text)) return;
  const before = spans.length > 1 ? spans[spans.length - 2].literal.text : node.head.text;
  if (spans.length === 1 && before === '') return last.expression;
  return separator.test(before) ? last.expression : undefined;
}

function isConstantSuffix(node: Expression): boolean {
  const suffix = strip(node);
  return ts.isStringLiteralLike(suffix) && !anySeparator.test(suffix.text);
}

// Local names of fs functions imported under another name: `import { writeFileSync as save }` or
// `const { writeFileSync: save } = require('fs')`.
const fsAliasCache = new WeakMap<SourceFile, Map<string, string>>();
function fsAliases(file: SourceFile): Map<string, string> {
  let aliases = fsAliasCache.get(file);
  if (aliases) return aliases;
  aliases = new Map();
  for (const statement of file.statements) {
    if (ts.isImportDeclaration(statement)) addImportAliases(statement, aliases);
    if (!ts.isVariableStatement(statement)) continue;
    for (const declaration of statement.declarationList.declarations) addRequireAliases(declaration, aliases);
  }
  fsAliasCache.set(file, aliases);
  return aliases;
}

function isFsModule(specifier: Node | undefined): boolean {
  return !!specifier && ts.isStringLiteral(specifier) && fsModules.has(specifier.text.replace(/^node:/, ''));
}

function addImportAliases(statement: ImportDeclaration, aliases: Map<string, string>) {
  const bindings = statement.importClause?.namedBindings;
  if (!isFsModule(statement.moduleSpecifier) || !bindings || !ts.isNamedImports(bindings)) return;
  for (const element of bindings.elements)
    if (element.propertyName) aliases.set(element.name.text, nameText(element.propertyName) ?? '');
}

function addRequireAliases(declaration: VariableDeclaration, aliases: Map<string, string>) {
  const required = strip(declaration.initializer);
  if (!ts.isObjectBindingPattern(declaration.name) || !required || !ts.isCallExpression(required)) return;
  const callee = strip(required.expression);
  if (!ts.isIdentifier(callee) || callee.text !== 'require' || !isFsModule(required.arguments[0])) return;
  for (const element of declaration.name.elements)
    if (element.propertyName && ts.isIdentifier(element.name))
      aliases.set(element.name.text, nameText(element.propertyName) ?? '');
}

function fsDestination(call: CallExpression, context: SecurityRuleContext): Expression | undefined {
  const callee = strip(call.expression);
  const calledName = ts.isIdentifier(callee)
    ? (fsAliases(call.getSourceFile()).get(callee.text) ?? callee.text)
    : ts.isPropertyAccessExpression(callee)
      ? callee.name.text
      : '';
  if (!destinationIndex.has(calledName.replace(/Sync$/, ''))) return;
  const library = context.libraryCall(call);
  if (!library?.module || !fsModules.has(library.module)) return;
  const index = destinationIndex.get((library.method ?? library.exported ?? '').replace(/Sync$/, ''));
  return index === undefined ? undefined : call.arguments[index];
}

// `fs.createWriteStream(path.join(dir, info.filename))` and the other fs writes. A write path-traversal
// reports is left to it, so one write gets one finding; one it clears by a containment check still
// overwrites earlier uploads of the same name.
function checkClientNameWrite(call: CallExpression, context: SecurityRuleContext) {
  const destination = fsDestination(call, context);
  if (!destination || ts.isSpreadElement(destination)) return;
  if (!isClientName(storedName(destination, context), context)) return;
  if (uncontainedPathTrace(call, context)) return;
  context.report(call, ruleId, message);
}

// express-fileupload `file.mv(path.join(dir, file.name))`.
function checkFileUploadMove(call: CallExpression, context: SecurityRuleContext) {
  const callee = strip(call.expression);
  if (!ts.isPropertyAccessExpression(callee) || callee.name.text !== 'mv') return;
  const [destination] = call.arguments;
  if (!destination || ts.isSpreadElement(destination)) return;
  if (!context.isPackageType(callee.expression, fileUploadPackages, ['UploadedFile'])) return;
  if (isClientName(storedName(destination, context), context)) context.report(call, ruleId, message);
}

// Adonis `file.move(dir, { name: file.clientName })` and `file.moveToDisk(key, …)`.
function checkAdonisMove(call: CallExpression, context: SecurityRuleContext) {
  const callee = strip(call.expression);
  if (!ts.isPropertyAccessExpression(callee) || !adonisMoves.has(callee.name.text)) return;
  if (!context.isPackageType(callee.expression, ['@adonisjs/bodyparser'], ['MultipartFile'])) return;
  const named = call.arguments.some((argument) => isClientName(propertyValue(argument, 'name'), context));
  const keyed = callee.name.text === 'moveToDisk' && isClientName(storedName(call.arguments[0], context), context);
  if (named || keyed) context.report(call, ruleId, message);
}

// formidable `filename: (name, ext, part) => part.originalFilename` (or `name + ext`, which formidable
// splits from the client's name) decides the stored name.
function checkFormidableRename(call: CallExpression | NewExpression, context: SecurityRuleContext) {
  const options = strip(call.arguments?.[0]);
  if (!options || !ts.isObjectLiteralExpression(options) || !isFormidableFactory(call, context)) return;
  for (const property of options.properties) {
    if (nameText(property.name) !== 'filename') continue;
    const callback = namedCallback(
      ts.isPropertyAssignment(property) ? property.initializer : property,
      context.checker,
    );
    if (!callback) continue;
    for (const returned of returnedValues(callback))
      if (isClientName(returned, context) || joinsNameAndExtension(returned, callback, context))
        context.report(returned, ruleId, message);
  }
}

function returnedValues(callback: FunctionLikeDeclaration): Expression[] {
  const body = callback.body;
  if (!body) return [];
  if (!ts.isBlock(body)) return [body];
  const values: Expression[] = [];
  (function visit(node: Node): void {
    if (ts.isFunctionLike(node)) return;
    if (ts.isReturnStatement(node) && node.expression) values.push(node.expression);
    ts.forEachChild(node, visit);
  })(body);
  return values;
}

function isParameterAt(
  node: Expression,
  callback: FunctionLikeDeclaration,
  index: number,
  context: SecurityRuleContext,
) {
  const value = strip(node);
  return ts.isIdentifier(value) && declarationOf(value, context) === callback.parameters[index];
}

// `name + ext` or `${name}${ext}` from formidable's first two rename arguments.
function joinsNameAndExtension(node: Expression, callback: FunctionLikeDeclaration, context: SecurityRuleContext) {
  const value = strip(node);
  if (ts.isBinaryExpression(value) && value.operatorToken.kind === ts.SyntaxKind.PlusToken)
    return isParameterAt(value.left, callback, 0, context) && isParameterAt(value.right, callback, 1, context);
  if (!ts.isTemplateExpression(value) || value.head.text !== '' || value.templateSpans.length !== 2) return false;
  const [first, second] = value.templateSpans;
  return (
    first.literal.text === '' &&
    second.literal.text === '' &&
    isParameterAt(first.expression, callback, 0, context) &&
    isParameterAt(second.expression, callback, 1, context)
  );
}

function checkUploadWrite(call: CallExpression, context: SecurityRuleContext) {
  checkClientNameWrite(call, context);
  checkFileUploadMove(call, context);
  checkAdonisMove(call, context);
  checkFormidableRename(call, context);
}

export { checkUploadWrite, checkFormidableRename, returnedValues };
