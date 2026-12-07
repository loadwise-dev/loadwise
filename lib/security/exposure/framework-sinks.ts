// Framework-specific receivers for the frontend security rules: Angular `ElementRef`, `Renderer2`
// and `@HostListener`, Solid JSX, Lit's unsafe directives and React Native AsyncStorage. Each one is
// recognised by its import or declared type, never by a variable name.
import { ts } from '../../performance/engine/compiler.js';
import { typeAnnotationOf } from '../declarations.js';
import { nearestManifestAnswer, declaredRange } from './package-manifest.js';
import { normalizeSlashes } from '../../shared/system/posix-path.js';
import { unwrapAwaited as unwrap } from './literals.js';
import type { CallExpression, Expression, MethodDeclaration, Node, SourceFile } from 'typescript';
import type { CheckerAdapter } from '../../shared/types.js';
import type { Manifest } from './package-manifest.js';

const ANGULAR_CORE = '@angular/core';
const ANGULAR_CORE_PATH = /\/node_modules\/@angular\/core\//;
const HOST_MESSAGE_EVENT = 'window:message';
const EVENT_ARGUMENT = '$event';
const SENDER_ARGUMENTS = /^\$event\??\.(?:origin|source)\b/;
const DATA_ARGUMENT = /^\$event\??\.data\b/;
const JSX_IMPORT_SOURCE_PRAGMA = /@jsxImportSource\s+(\S+)/;
const SOLID_MODULE = /^(?:solid-js(?:\/|$)|@solidjs\/)/;
// Renderers whose JSX is not Solid's; a manifest naming one of them is not read as a Solid app.
const OTHER_JSX_RUNTIMES = ['react', 'react-dom', 'preact'];
const LIT_UNSAFE_MODULE = /^lit(?:-html)?\/directives\/unsafe-(?:html|svg|mathml)(?:\.js)?$/;
const LIT_UNSAFE_DIRECTIVES = new Set(['unsafeHTML', 'unsafeSVG', 'unsafeMathML']);
const ASYNC_STORAGE_MODULE = '@react-native-async-storage/async-storage';

function declarationOf(node: Node, checker: CheckerAdapter): Node | undefined {
  return checker.getSymbolAtLocation(node)?.declarations?.[0];
}

// `import { X as local } from 'module'` -> { module, exported: 'X' }; default imports export 'default'.
function importOf(declaration: Node | undefined) {
  if (!declaration || (!ts.isImportSpecifier(declaration) && !ts.isImportClause(declaration))) return;
  const statement = ts.findAncestor(declaration, ts.isImportDeclaration);
  if (!statement || !ts.isStringLiteral(statement.moduleSpecifier)) return;
  const exported = ts.isImportSpecifier(declaration) ? (declaration.propertyName ?? declaration.name).text : 'default';
  return { module: statement.moduleSpecifier.text, exported };
}

function isImportedFrom(node: Node, checker: CheckerAdapter, module: string, exported: string) {
  const binding = importOf(declarationOf(node, checker));
  return binding?.module === module && binding.exported === exported;
}

// `el: ElementRef` or `private renderer: Renderer2` annotated with the @angular/core import; this
// holds even when Angular's types are not installed and the value is typed `any`.
function annotatedWithAngular(node: Expression, className: string, checker: CheckerAdapter) {
  const name = ts.isPropertyAccessExpression(node) ? node.name : node;
  if (!ts.isIdentifier(name)) return false;
  const declaration = declarationOf(name, checker);
  const annotation = declaration && typeAnnotationOf(declaration);
  if (!annotation || !ts.isTypeReferenceNode(annotation) || !ts.isIdentifier(annotation.typeName)) return false;
  return isImportedFrom(annotation.typeName, checker, ANGULAR_CORE, className);
}

function isAngularInstance(expression: Expression, className: string, checker: CheckerAdapter) {
  const node = unwrap(expression);
  const symbol = checker.getTypeAtLocation(node).getSymbol();
  const typed =
    symbol?.name === className &&
    (symbol.declarations ?? []).some((declaration) =>
      ANGULAR_CORE_PATH.test(normalizeSlashes(declaration.getSourceFile().fileName)),
    );
  return typed || annotatedWithAngular(node, className, checker);
}

// `this.host.nativeElement`, or a `const` holding it: Angular types it `any`, so the DOM rules cannot
// see that it is an element.
function isAngularNativeElement(expression: Expression, checker: CheckerAdapter, followed = false): boolean {
  const node = unwrap(expression);
  if (ts.isPropertyAccessExpression(node) && node.name.text === 'nativeElement')
    return isAngularInstance(node.expression, 'ElementRef', checker);
  if (followed || !ts.isIdentifier(node)) return false;
  const declaration = declarationOf(node, checker);
  const isConst =
    declaration !== undefined &&
    ts.isVariableDeclaration(declaration) &&
    Boolean(declaration.parent.flags & ts.NodeFlags.Const);
  return (
    isConst && declaration.initializer !== undefined && isAngularNativeElement(declaration.initializer, checker, true)
  );
}

// `this.renderer.setProperty(el, 'innerHTML', html)` -> the property name and the value.
function rendererHtmlProperty(call: CallExpression, receiver: Expression, checker: CheckerAdapter) {
  const [, property, value] = call.arguments;
  const name = property && unwrap(property);
  if (!value || !name || !ts.isStringLiteralLike(name)) return;
  if (!isAngularInstance(receiver, 'Renderer2', checker)) return;
  return { property: name.text, value };
}

type HostMessageListener =
  { kind: 'event'; handler: MethodDeclaration; eventIndex: number } | { kind: 'data-only'; handler: MethodDeclaration };

function argumentTexts(argument: Expression | undefined): string[] | undefined {
  const list = argument && unwrap(argument);
  if (!list || !ts.isArrayLiteralExpression(list)) return;
  if (!list.elements.every(ts.isStringLiteralLike)) return;
  return list.elements.map((element) => (ts.isStringLiteralLike(element) ? element.text.trim() : ''));
}

// Whether the method body reads the parameter at `index`.
function readsParameter(handler: MethodDeclaration, index: number, checker: CheckerAdapter) {
  const parameter = handler.parameters[index];
  const symbol = parameter && ts.isIdentifier(parameter.name) ? checker.getSymbolAtLocation(parameter.name) : undefined;
  if (!symbol || !handler.body) return false;
  return (function visit(node: Node): boolean {
    if (ts.isIdentifier(node) && checker.getSymbolAtLocation(node) === symbol) return true;
    return ts.forEachChild(node, visit) ?? false;
  })(handler.body);
}

// `@HostListener('window:message', ['$event']) onMessage(event) {...}`: the method and the parameter
// that receives the event. Passing only `$event.data` leaves the method no way to check the sender.
// A separately mapped `$event.origin` or `$event.source` counts as a sender check.
function hostMessageListener(call: CallExpression, checker: CheckerAdapter): HostMessageListener | undefined {
  const callee = unwrap(call.expression);
  const decorator = call.parent;
  if (!ts.isDecorator(decorator) || !ts.isMethodDeclaration(decorator.parent) || !ts.isIdentifier(callee)) return;
  const [eventName, argumentList] = call.arguments;
  if (!eventName || !ts.isStringLiteralLike(eventName) || eventName.text.trim() !== HOST_MESSAGE_EVENT) return;
  if (!isImportedFrom(callee, checker, ANGULAR_CORE, 'HostListener')) return;
  const texts = argumentTexts(argumentList);
  if (!texts) return;
  const handler = decorator.parent;
  if (texts.some((text) => SENDER_ARGUMENTS.test(text))) return;
  const eventIndex = texts.indexOf(EVENT_ARGUMENT);
  if (eventIndex !== -1) return { kind: 'event', handler, eventIndex };
  const dataIndex = texts.findIndex((text) => DATA_ARGUMENT.test(text));
  return dataIndex !== -1 && readsParameter(handler, dataIndex, checker) ? { kind: 'data-only', handler } : undefined;
}

// TypeScript reads `@jsxImportSource` only from the comments before the file's first token.
function jsxImportSourcePragma(text: string) {
  for (const range of ts.getLeadingCommentRanges(text, 0) ?? []) {
    const runtime = JSX_IMPORT_SOURCE_PRAGMA.exec(text.slice(range.pos, range.end))?.[1];
    if (runtime !== undefined) return runtime;
  }
}

function manifestIsSolid(manifest: Manifest): boolean | undefined {
  if (OTHER_JSX_RUNTIMES.some((name) => declaredRange(manifest, name) !== undefined)) return false;
  return declaredRange(manifest, 'solid-js') !== undefined ? true : undefined;
}

// Whether JSX in a file compiles with Solid, which writes `innerHTML` and URL props to the DOM as
// given. A `@jsxImportSource` pragma decides; then a solid-js import; then the nearest package.json
// that declares a JSX runtime, which must be solid-js alone.
function isSolidJsxFile(sourceFile: SourceFile) {
  const pragma = jsxImportSourcePragma(sourceFile.text);
  if (pragma !== undefined) return SOLID_MODULE.test(pragma);
  const importsSolid = sourceFile.statements.some(
    (statement) =>
      ts.isImportDeclaration(statement) &&
      ts.isStringLiteral(statement.moduleSpecifier) &&
      SOLID_MODULE.test(statement.moduleSpecifier.text),
  );
  return importsSolid || nearestManifestAnswer(sourceFile.fileName, manifestIsSolid);
}

// `unsafeHTML(x)`, `unsafeSVG(x)` imported from `lit/directives/*` or `lit-html/directives/*`.
function litUnsafeDirective(call: CallExpression, checker: CheckerAdapter) {
  const callee = unwrap(call.expression);
  if (!ts.isIdentifier(callee)) return;
  const binding = importOf(declarationOf(callee, checker));
  if (!binding || !LIT_UNSAFE_MODULE.test(binding.module) || !LIT_UNSAFE_DIRECTIVES.has(binding.exported)) return;
  return binding.exported;
}

// `AsyncStorage.setItem(...)` with the default import of the community AsyncStorage package.
function isAsyncStorage(receiver: Expression, checker: CheckerAdapter) {
  const node = unwrap(receiver);
  return ts.isIdentifier(node) && isImportedFrom(node, checker, ASYNC_STORAGE_MODULE, 'default');
}

export {
  hostMessageListener,
  isAngularNativeElement,
  isAsyncStorage,
  isSolidJsxFile,
  litUnsafeDirective,
  rendererHtmlProperty,
};
