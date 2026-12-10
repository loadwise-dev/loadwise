// secret-in-log: a credential-like value passed to a logger call.
import { ts } from '../../performance/engine/compiler.js';
import { directGetterValue, isUnshadowedGlobal, staticPropertyName } from '../../shared/analysis/ast-semantics.js';
import { classifyExecutionContext } from '../../shared/analysis/execution-context.js';
import { loggerLibraryOf } from '../../shared/analysis/logger-libraries.js';
import { optionObject } from '../../shared/analysis/logger-options.js';
import { unwrap, nameText, chainRootName } from './literals.js';
import { redactionCovers, type BindingPath } from './pino-redaction.js';
import type {
  CallExpression,
  Expression,
  Node,
  ObjectLiteralElementLike,
  ObjectLiteralExpression,
  PropertyAssignment,
  ShorthandPropertyAssignment,
  SourceFile,
  Statement,
} from 'typescript';
import type { CheckerAdapter, SecurityRuleContext } from '../../shared/types.js';

const ruleId = 'secret-in-log';
const logMethods = new Set(['log', 'info', 'debug', 'warn', 'error', 'verbose', 'trace', 'fatal']);
// The full last name segment; `tokenId`, `hasPassword` and `tokens` describe the secret without
// being it.
const secretNamePattern =
  /^(?:password|passwd|pwd|secret|clientSecret|token|accessToken|refreshToken|idToken|apiKey|authorization|cookie|privateKey|cardNumber|cvv|ssn)$/i;
const loggerNamePattern = /^(?:console|log|logger|_logger)$|Logger$/;
const requestPattern = /^(?:req|request)$/;
const requestObjectNames = new Set(['body', 'headers']);
const joiningOperators = () =>
  new Set([ts.SyntaxKind.PlusToken, ts.SyntaxKind.QuestionQuestionToken, ts.SyntaxKind.BarBarToken]);
const wholeRequestReason = 'The whole request is logged; confirm it carries no credentials.';
const commandSource = /\.command\.[cm]?[jt]s$/i;
const commandPackages = new Set(['commander', 'nest-commander']);
const credentialFactory = /^(?:generate|create|issue|mint)(?:[A-Z]\w*)?(?:Token|Key|Secret|Password)$/;

// A library logger's `child(bindings)` writes the bindings into every later line.
function childLibrary(call: CallExpression, checker: CheckerAdapter): string | undefined {
  const callee = unwrap(call.expression);
  if (!ts.isPropertyAccessExpression(callee) || callee.name.text !== 'child' || !call.arguments.length) return;
  return loggerLibraryOf(callee, checker);
}

// A logger named like one, or any receiver whose method a logging library declares.
function isLoggerCall(call: CallExpression, checker: CheckerAdapter) {
  const callee = unwrap(call.expression);
  if (!ts.isPropertyAccessExpression(callee)) return false;
  const method = callee.name.text;
  if (!logMethods.has(method)) return false;
  const receiver = unwrap(callee.expression);
  const name = ts.isIdentifier(receiver)
    ? receiver.text
    : ts.isPropertyAccessExpression(receiver)
      ? receiver.name.text
      : '';
  return loggerNamePattern.test(name) || loggerLibraryOf(callee, checker) !== undefined;
}

function isScalarType(node: Node, checker: CheckerAdapter) {
  const type = checker.getTypeAtLocation(node);
  return Boolean(type.flags & (ts.TypeFlags.NumberLike | ts.TypeFlags.BooleanLike | ts.TypeFlags.BigIntLike));
}

function lastSegment(node: Node) {
  if (ts.isIdentifier(node)) return node.text;
  if (ts.isPropertyAccessExpression(node)) return node.name.text;
  if (ts.isElementAccessExpression(node) && ts.isStringLiteralLike(node.argumentExpression))
    return node.argumentExpression.text;
}

function isJsonStringify(node: CallExpression) {
  const callee = unwrap(node.expression);
  return (
    ts.isPropertyAccessExpression(callee) &&
    callee.name.text === 'stringify' &&
    ts.isIdentifier(callee.expression) &&
    callee.expression.text === 'JSON'
  );
}

// A replacer function that names a secret, as in `(key, value) => (/password/i.test(key) ? '***' :
// value)`.
const maskedSecretWords = /password|passwd|secret|token|authorization|apikey|api_key|cookie/i;

function isMaskingReplacer(argument: Expression | undefined, checker: CheckerAdapter) {
  let replacer: Node | undefined = unwrap(argument);
  if (replacer && ts.isIdentifier(replacer)) {
    const declaration = checker.getSymbolAtLocation(replacer)?.valueDeclaration;
    replacer = declaration && ts.isVariableDeclaration(declaration) ? unwrap(declaration.initializer) : declaration;
  }
  return !!replacer && ts.isFunctionLike(replacer) && maskedSecretWords.test(replacer.getText());
}

function isWholeRequest(node: Expression, checker: CheckerAdapter) {
  let expression = unwrap(node);
  if (ts.isCallExpression(expression) && isJsonStringify(expression)) {
    if (isMaskingReplacer(expression.arguments[1], checker)) return false;
    expression = unwrap(expression.arguments[0]);
  }
  if (!expression) return false;
  return (
    ts.isPropertyAccessExpression(expression) &&
    requestObjectNames.has(expression.name.text) &&
    requestPattern.test(chainRootName(expression) ?? '')
  );
}

// Secret-named values inside a logged argument. Calls are not entered: `mask(token)` and
// `token.slice(0, 4)` hand the log something other than the secret. A secret-named value in a
// logged argument: the expression, or the object property that holds it.
type SecretNode = Expression | PropertyAssignment | ShorthandPropertyAssignment;

interface SecretSite {
  node: SecretNode;
  name: string;
  /** Where to report a secret read through a `const` alias or spread rather than written in place. */
  at?: Node;
  path?: BindingPath;
}

function isNullishArgument(argument: Expression | undefined, checker: CheckerAdapter): boolean {
  if (!argument) return true;
  const value = unwrap(argument);
  if (value.kind === ts.SyntaxKind.NullKeyword) return true;
  return ts.isIdentifier(value) && isUnshadowedGlobal(value, 'undefined', checker);
}

function collectSecrets(
  expression: Expression,
  secrets: SecretSite[],
  checker: CheckerAdapter,
  serialized = false,
): void {
  const node = unwrap(expression);
  if (!node) return;
  if (ts.isCallExpression(node) && isJsonStringify(node)) {
    const callee = unwrap(node.expression);
    if (
      ts.isPropertyAccessExpression(callee) &&
      ts.isIdentifier(callee.expression) &&
      isUnshadowedGlobal(callee.expression, 'JSON', checker) &&
      isNullishArgument(node.arguments[1], checker)
    ) {
      const payload = node.arguments[0] && unwrap(node.arguments[0]);
      if (payload && (ts.isObjectLiteralExpression(payload) || ts.isArrayLiteralExpression(payload))) {
        collectSecrets(payload, secrets, checker, true);
      }
    }
    return;
  }
  if (ts.isTemplateExpression(node))
    return node.templateSpans.forEach((span) => collectSecrets(span.expression, secrets, checker, serialized));
  if (ts.isBinaryExpression(node) && joiningOperators().has(node.operatorToken.kind)) {
    collectSecrets(node.left, secrets, checker, serialized);
    return collectSecrets(node.right, secrets, checker, serialized);
  }
  if (ts.isArrayLiteralExpression(node))
    return node.elements.forEach((element) => collectSecrets(element, secrets, checker, serialized));
  if (ts.isObjectLiteralExpression(node)) {
    // A custom toJSON decides what JSON.stringify emits, so the sibling properties may never be logged.
    // Raw logger arguments are inspected instead, so toJSON does not protect them.
    if (serialized && node.properties.some((property) => property.name && nameText(property.name) === 'toJSON')) return;
    // A later spread may overwrite an earlier property (`{ token, ...redacted }`), so serialized
    // properties written before a spread are skipped rather than risk a false positive.
    const lastSpreadIndex = serialized
      ? node.properties.findLastIndex((property) => ts.isSpreadAssignment(property))
      : -1;
    return node.properties.forEach((property, index) => {
      if (index < lastSpreadIndex) return;
      collectProperty(property, secrets, checker, serialized);
    });
  }
  if (!ts.isIdentifier(node) && !ts.isPropertyAccessExpression(node) && !ts.isElementAccessExpression(node)) return;
  const name = lastSegment(node) ?? '';
  if (secretNamePattern.test(name)) secrets.push({ node, name });
}

function collectProperty(
  property: ObjectLiteralElementLike,
  secrets: SecretSite[],
  checker: CheckerAdapter,
  serialized: boolean,
) {
  if (ts.isShorthandPropertyAssignment(property)) {
    if (secretNamePattern.test(property.name.text)) secrets.push({ node: property, name: property.name.text });
    return;
  }
  if (ts.isSpreadAssignment(property)) return;
  if (!ts.isPropertyAssignment(property)) return;
  const value = unwrap(property.initializer);
  const key = nameText(property.name);
  // JSON.stringify omits properties whose value is undefined, so nothing is logged for them.
  if (serialized && ts.isIdentifier(value) && isUnshadowedGlobal(value, 'undefined', checker)) return;
  const isReference =
    ts.isIdentifier(value) || ts.isPropertyAccessExpression(value) || ts.isElementAccessExpression(value);
  if (isReference && key && secretNamePattern.test(key)) secrets.push({ node: property, name: key });
  else collectSecrets(value, secrets, checker, serialized);
}

// Child bindings stay on every later line, so a `const` object or a spread handed to `child(...)` is
// read too; its secrets are reported at the reference in the call.
const maxBindingDepth = 3;

function childBindingPath(path: BindingPath | undefined, key: string | undefined): BindingPath | undefined {
  return path && [...path, key];
}

function collectBindingSecrets(argument: Expression, secrets: SecretSite[], checker: CheckerAdapter): void {
  const groups: SecretSite[][] = [];

  function record(found: SecretSite[], path: BindingPath | undefined, at?: Node): void {
    if (found.length) groups.push(found.map((site) => ({ ...site, at, path })));
  }

  function collect(
    value: Expression,
    path: BindingPath | undefined,
    at?: Node,
    depth = 0,
    {
      writtenKeys = new Set<string>(),
      spreadIndices = false,
    }: { writtenKeys?: Set<string>; spreadIndices?: boolean } = {},
  ): boolean {
    const bindings = unwrap(value);
    const aliased = ts.isIdentifier(bindings) && depth < maxBindingDepth ? optionObject(bindings, checker) : undefined;
    if (
      aliased &&
      (ts.isObjectLiteralExpression(aliased) || ts.isArrayLiteralExpression(aliased) || ts.isIdentifier(aliased))
    )
      return collect(aliased, path, at ?? bindings, depth + 1, { writtenKeys, spreadIndices });

    if (ts.isArrayLiteralExpression(bindings)) {
      const firstSpread = bindings.elements.findIndex(ts.isSpreadElement);
      for (let index = bindings.elements.length - 1; index >= 0; index--) {
        const element = bindings.elements[index];
        const key = !spreadIndices && (firstSpread === -1 || index < firstSpread) ? String(index) : undefined;
        if (ts.isSpreadElement(element))
          collect(element.expression, path, at ?? element, depth + 1, { spreadIndices: true });
        else collect(element, childBindingPath(path, key), at, depth);
      }
      return false;
    }

    if (!ts.isObjectLiteralExpression(bindings)) {
      const found: SecretSite[] = [];
      collectSecrets(bindings, found, checker);
      record(found, spreadIndices ? childBindingPath(path, undefined) : path, at);
      return false;
    }

    return collectProperties(bindings, spreadIndices ? undefined : path, at, depth, writtenKeys);
  }

  function collectProperties(
    bindings: ObjectLiteralExpression,
    path: BindingPath | undefined,
    at: Node | undefined,
    depth: number,
    writtenKeys: Set<string>,
  ): boolean {
    // Visit the last writer of a known key first, including keys supplied by readable spreads.
    for (const property of bindings.properties.toReversed()) {
      if (ts.isSpreadAssignment(property)) {
        collect(property.expression, path, at ?? property.expression, depth + 1, { writtenKeys });
        continue;
      }
      const key = staticPropertyName(property.name, checker);
      if (key !== undefined && writtenKeys.has(key)) continue;
      if (
        key !== undefined &&
        (ts.isPropertyAssignment(property) ||
          ts.isShorthandPropertyAssignment(property) ||
          ts.isGetAccessorDeclaration(property))
      )
        writtenKeys.add(key);
      checkPropertyValue(property, childBindingPath(path, key), at, depth);
      // An unresolved computed property name cannot be shown to overwrite earlier known properties.
    }
    return true;
  }

  function checkPropertyValue(
    property: ObjectLiteralElementLike,
    nestedPath: BindingPath | undefined,
    at: Node | undefined,
    depth: number,
  ) {
    if (ts.isGetAccessorDeclaration(property)) {
      const value = directGetterValue(property);
      if (value) collect(value, nestedPath, at, depth);
      return;
    }
    const initializer = ts.isPropertyAssignment(property) ? unwrap(property.initializer) : undefined;
    if (initializer && (ts.isObjectLiteralExpression(initializer) || ts.isArrayLiteralExpression(initializer))) {
      collect(initializer, nestedPath, at, depth);
      return;
    }
    const found: SecretSite[] = [];
    collectProperty(property, found, checker, false);
    if (!found.length && initializer && ts.isIdentifier(initializer)) {
      const literal = depth < maxBindingDepth ? optionObject(initializer, checker) : undefined;
      if (literal && (ts.isObjectLiteralExpression(literal) || ts.isArrayLiteralExpression(literal)))
        collect(literal, nestedPath, at ?? initializer, depth + 1);
    }
    record(found, nestedPath, at);
  }

  collect(argument, []);
  for (const group of groups.reverse()) secrets.push(...group);
}

function requestObjectText(argument: Expression) {
  const expression = unwrap(argument);
  return ts.isCallExpression(expression) ? unwrap(expression.arguments[0]).getText() : expression.getText();
}

function isCommandOutput(call: CallExpression, sourceFile: SourceFile) {
  if (
    !commandSource.test(sourceFile.fileName) ||
    (ts.isPropertyAccessExpression(call.expression) ? call.expression.name.text : undefined) !== 'log'
  )
    return false;
  return sourceFile.statements.some(
    (statement: Statement) =>
      ts.isImportDeclaration(statement) &&
      ts.isStringLiteral(statement.moduleSpecifier) &&
      commandPackages.has(statement.moduleSpecifier.text),
  );
}

function isNewCredential(node: SecretNode, call: CallExpression, checker: CheckerAdapter) {
  const value = ts.isShorthandPropertyAssignment(node) ? node.name : node;
  const binding = ts.isPropertyAccessExpression(value) ? unwrap(value.expression) : value;
  if (!ts.isIdentifier(binding)) return false;
  const declaration = checker.getSymbolAtLocation(binding)?.valueDeclaration;
  if (!declaration || !ts.isVariableDeclaration(declaration) || !(declaration.parent.flags & ts.NodeFlags.Const))
    return false;
  if (ts.findAncestor(declaration, ts.isFunctionLike) !== ts.findAncestor(call, ts.isFunctionLike)) return false;
  let initializer = unwrap(declaration.initializer);
  if (initializer && ts.isAwaitExpression(initializer)) initializer = unwrap(initializer.expression);
  if (!initializer || !ts.isCallExpression(initializer)) return false;
  const factory = lastSegment(unwrap(initializer.expression));
  return Boolean(factory && credentialFactory.test(factory));
}

// The arguments a call writes to the log, and for a child logger the library that created it.
function loggedArguments(call: CallExpression, checker: CheckerAdapter) {
  const library = childLibrary(call, checker);
  if (library !== undefined) return { library, logged: call.arguments.slice(0, 1) };
  return isLoggerCall(call, checker) ? { library, logged: call.arguments } : undefined;
}

// pino censors the paths of a `redact` option set on the child or a logger it descends from.
function isRedacted(site: SecretSite, call: CallExpression, library: string | undefined, checker: CheckerAdapter) {
  return library === 'pino' && redactionCovers(call, site.path, checker);
}

function check(call: CallExpression, context: SecurityRuleContext) {
  const target = loggedArguments(call, context.checker);
  if (!target) return;
  const commandOutput = isCommandOutput(call, context.sourceFile);
  const runtime = classifyExecutionContext(context.sourceFile).runtime;
  const cliOrTestReason =
    runtime === 'cli-tooling' || runtime === 'test-fixture'
      ? 'Runs in CLI or test tooling rather than a server request path.'
      : undefined;
  for (const argument of target.logged) {
    if (isWholeRequest(argument, context.checker)) {
      const name = requestObjectText(argument);
      context.report(argument, ruleId, messageFor(name), cliOrTestReason ?? wholeRequestReason);
      continue;
    }
    const secrets: SecretSite[] = [];
    if (target.library === undefined) collectSecrets(argument, secrets, context.checker);
    else collectBindingSecrets(argument, secrets, context.checker);
    for (const site of secrets) {
      const { node, name } = site;
      if (commandOutput && isNewCredential(node, call, context.checker)) continue;
      if (isRedacted(site, call, target.library, context.checker)) continue;
      if (!isScalarType(ts.isShorthandPropertyAssignment(node) ? node.name : node, context.checker))
        context.report(site.at ?? node, ruleId, messageFor(name), cliOrTestReason);
    }
  }
}

function messageFor(name: string) {
  return `\`${name}\` is written to the log, where it outlives the request and is readable by anyone with log access. Log an identifier or a redacted value instead.`;
}

export { check };
