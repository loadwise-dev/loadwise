import { ts } from '../../shared/analysis/compiler.js';
import { calleeName } from '../analysis/call-syntax.js';
import { parameterName } from '../request/request-handlers.js';
import { chainRoot } from '../request/request-inputs.js';
import { isUnshadowedGlobal, staticPropertyName, unwrapExpression } from '../../shared/analysis/ast-semantics.js';
import type {
  BindingElement,
  CallExpression,
  ElementAccessExpression,
  Expression,
  Identifier,
  Node,
  ParameterDeclaration,
  PropertyAccessExpression,
  SignatureDeclaration,
} from 'typescript';
import type { CheckerAdapter, TypeAdapter } from '../../shared/types.js';

/**
 * What kind of outside data a value is: a file next to the code, a read file, a call, the
 * environment, a request or a message.
 */
export type OutsideInputKind = 'local-file' | 'file' | 'call' | 'env' | 'request' | 'message';

const REQUEST_MEMBERS = new Set(['body', 'query', 'params', 'headers', 'cookies', 'signedCookies']);
const REQUEST_DECORATORS = new Set(['Body', 'Query', 'Param', 'Headers']);
const REQUEST_OBJECT = /^req(?:uest)?$/;
const MESSAGE_ROOT = /msg|message|event|record|job|payload|delivery|envelope/i;
const MESSAGE_MEMBERS = new Set(['data', 'value', 'content', 'body']);
export const READ_FILE = /^readFile(?:Sync)?$/;
const BROWSER_STORAGE = new Set(['localStorage', 'sessionStorage']);
export const STRING_CONVERSIONS = new Set(['toString', 'trim', 'String']);
export const MAX_ALIAS_DEPTH = 3;

export const PATH_BUILDERS = new Set(['join', 'resolve', 'normalize']);
const URL_WITH_BASE_ARGUMENTS = 2;

export function hasRequestDecorator(parameter: ParameterDeclaration): boolean {
  return !!parameter.modifiers?.some(
    (modifier) =>
      ts.isDecorator(modifier) &&
      ts.isCallExpression(modifier.expression) &&
      ts.isIdentifier(modifier.expression.expression) &&
      REQUEST_DECORATORS.has(modifier.expression.expression.text),
  );
}

// `import.meta.dirname` or `import.meta.url`.
export function isImportMetaMember(node: Node, member: string): boolean {
  return (
    ts.isPropertyAccessExpression(node) &&
    node.name.text === member &&
    ts.isMetaProperty(node.expression) &&
    node.expression.keywordToken === ts.SyntaxKind.ImportKeyword
  );
}

// `new URL('./data.json', import.meta.url)`: a fixed file beside the module.
function isModuleRelativeUrl(node: Node): boolean {
  if (!ts.isNewExpression(node) || !ts.isIdentifier(node.expression) || node.expression.text !== 'URL') return false;
  const urlArguments = node.arguments;
  if (urlArguments?.length !== URL_WITH_BASE_ARGUMENTS) return false;
  return ts.isStringLiteralLike(urlArguments[0]) && isImportMetaMember(ts.skipOuterExpressions(urlArguments[1]), 'url');
}

interface JsonInputScopeLookups {
  localInitializer(identifier: Identifier): Expression | undefined;
  enclosingFunction(node: Node): SignatureDeclaration | undefined;
}

export function createJsonInputOrigin({ localInitializer, enclosingFunction }: JsonInputScopeLookups) {
  function declaringParameter(identifier: Identifier): ParameterDeclaration | undefined {
    for (let scope = enclosingFunction(identifier); scope; scope = enclosingFunction(scope)) {
      const parameter = scope.parameters.find((item) => parameterName(item) === identifier.text);
      if (parameter) return parameter;
    }
  }

  function firstMember(access: PropertyAccessExpression | ElementAccessExpression): string | undefined {
    let current: PropertyAccessExpression | ElementAccessExpression = access;
    while (ts.isPropertyAccessExpression(current.expression) || ts.isElementAccessExpression(current.expression))
      current = current.expression;
    if (ts.isPropertyAccessExpression(current)) return current.name.text;
  }

  function isRequestRead(value: Expression, checker: CheckerAdapter): boolean {
    const root = chainRoot(value);
    if (!ts.isIdentifier(root)) return false;
    const parameter = checker.getSymbolAtLocation(root)?.declarations?.find(ts.isParameter);
    if (!parameter) return false;
    if (hasRequestDecorator(parameter)) return true;
    if (!ts.isPropertyAccessExpression(value) && !ts.isElementAccessExpression(value)) return false;
    const member = firstMember(value);
    return REQUEST_OBJECT.test(root.text) && member !== undefined && REQUEST_MEMBERS.has(member);
  }

  function isMessagePayload(value: Expression): boolean {
    if (!ts.isPropertyAccessExpression(value) || !MESSAGE_MEMBERS.has(value.name.text)) return false;
    const root = chainRoot(value);
    return ts.isIdentifier(root) && MESSAGE_ROOT.test(root.text);
  }

  function isOutsideCall(call: CallExpression): boolean {
    const callee = ts.skipOuterExpressions(call.expression);
    const name = calleeName(call) ?? '';
    if (READ_FILE.test(name)) return true;
    if (!ts.isPropertyAccessExpression(callee)) return false;
    const receiver = ts.skipOuterExpressions(callee.expression);
    if (name === 'getItem') return ts.isIdentifier(receiver) && BROWSER_STORAGE.has(receiver.text);
    // `await response.text()` on a fetch Response.
    return name === 'text' && call.arguments.length === 0 && ts.isAwaitExpression(call.parent);
  }

  // A file the tool ships next to its own code, such as `path.join(path.resolve(import.meta.dirname, '..'),
  // 'package.json')`, is not outside input: it is as trustworthy as the code that reads it. Every
  // other path part must be a literal, so
  // `path.join(import.meta.dirname, 'uploads', name)` still counts as outside input.
  function isBundledPath(node: Node, depth = 0): boolean {
    const value = ts.skipOuterExpressions(node);
    if (isImportMetaMember(value, 'dirname') || isModuleRelativeUrl(value)) return true;
    if (ts.isIdentifier(value)) {
      if (value.text === '__dirname') return true;
      const initializer = depth < MAX_ALIAS_DEPTH ? localInitializer(value) : undefined;
      return !!initializer && isBundledPath(initializer, depth + 1);
    }
    if (!ts.isCallExpression(value)) return false;
    const parts = value.arguments;
    return (
      parts.some((part) => isBundledPath(part, depth)) &&
      parts.every((part) => ts.isStringLiteralLike(part) || isBundledPath(part, depth))
    );
  }

  const DIRECTORY_LISTINGS = new Set(['readdir', 'readdirSync']);

  // `await readdir("fixed/folder")` or `readdirSync(...)`, with the folder itself project-local.
  function isLocalDirectoryListing(node: Node, depth: number): boolean {
    let value = ts.skipOuterExpressions(node);
    while (ts.isAwaitExpression(value)) value = ts.skipOuterExpressions(value.expression);
    if (ts.isIdentifier(value) && depth < MAX_ALIAS_DEPTH) {
      const initializer = localInitializer(value);
      return !!initializer && isLocalDirectoryListing(initializer, depth + 1);
    }
    return (
      ts.isCallExpression(value) &&
      DIRECTORY_LISTINGS.has(calleeName(value) ?? '') &&
      !!value.arguments[0] &&
      isProjectLocalPath(value.arguments[0], depth)
    );
  }

  // A file name taken from the listing of a fixed folder: `files.map((name) => ...)` over
  // `readdir("fixed/")`.
  function isListedFileName(identifier: Identifier, depth: number): boolean {
    const parameter = declaringParameter(identifier);
    const callback = parameter?.parent;
    const call = callback?.parent;
    if (!callback || !call || !ts.isCallExpression(call) || call.arguments[0] !== callback) return false;
    if (callback.parameters[0] !== parameter || !ts.isPropertyAccessExpression(call.expression)) return false;
    return isLocalDirectoryListing(call.expression.expression, depth + 1);
  }

  // A path built only from literals, `import.meta.dirname`, `process.cwd()` and the file names of a fixed
  // folder: it is read from the project's own disk, and no request can steer it.
  function isProjectLocalPath(node: Node, depth = 0): boolean {
    const value = ts.skipOuterExpressions(node);
    if (
      ts.isStringLiteralLike(value) ||
      value.getText() === '__dirname' ||
      value.getText() === 'import.meta.dirname' ||
      value.getText() === 'process.cwd()'
    )
      return true;
    if (ts.isBinaryExpression(value) && value.operatorToken.kind === ts.SyntaxKind.PlusToken)
      return isProjectLocalPath(value.left, depth) && isProjectLocalPath(value.right, depth);
    if (ts.isTemplateExpression(value))
      return value.templateSpans.every((span) => isProjectLocalPath(span.expression, depth));
    if (ts.isCallExpression(value))
      return (
        PATH_BUILDERS.has(calleeName(value) ?? '') && value.arguments.every((part) => isProjectLocalPath(part, depth))
      );
    if (!ts.isIdentifier(value) || depth >= MAX_ALIAS_DEPTH) return false;
    const initializer = localInitializer(value);
    if (initializer) return isProjectLocalPath(initializer, depth + 1);
    return isListedFileName(value, depth);
  }

  function isEnvRead(value: Node): boolean {
    const text = value.getText();
    return /^process\.env(?:\.|\[)/.test(text);
  }

  function outsideCallInput(
    value: CallExpression,
    checker: CheckerAdapter,
    depth: number,
    requireImmutableAlias: boolean,
  ): OutsideInputKind | undefined {
    const name = calleeName(value) ?? '';
    if (name === 'String') {
      const callee = unwrapExpression(value.expression);
      const argument = value.arguments[0];
      if (argument && isUnshadowedGlobal(callee, name, checker))
        return outsideInput(argument, checker, depth, requireImmutableAlias);
      return undefined;
    }
    if (STRING_CONVERSIONS.has(name)) {
      const inner = ts.isPropertyAccessExpression(value.expression) ? value.expression.expression : value.arguments[0];
      return inner && outsideInput(inner, checker, depth, requireImmutableAlias);
    }
    if (READ_FILE.test(name) && value.arguments[0] && isBundledPath(value.arguments[0])) return undefined;
    if (READ_FILE.test(name) && value.arguments[0] && isProjectLocalPath(value.arguments[0])) return 'local-file';
    return isOutsideCall(value) ? (READ_FILE.test(name) ? 'file' : 'call') : undefined;
  }

  // Which kind of outside input `value` is, following string conversions and local aliases.
  function outsideInput(
    node: Expression,
    checker: CheckerAdapter,
    depth = 0,
    requireImmutableAlias = false,
  ): OutsideInputKind | undefined {
    const value = ts.skipOuterExpressions(node);
    if (ts.isAwaitExpression(value)) return outsideInput(value.expression, checker, depth, requireImmutableAlias);
    if (ts.isBinaryExpression(value) && value.operatorToken.kind === ts.SyntaxKind.QuestionQuestionToken)
      return outsideInput(value.left, checker, depth, requireImmutableAlias);
    if (ts.isCallExpression(value)) return outsideCallInput(value, checker, depth, requireImmutableAlias);
    if (isEnvRead(value)) return 'env';
    if (isRequestRead(value, checker)) return 'request';
    if (isMessagePayload(value)) return 'message';
    if (ts.isIdentifier(value) && depth < MAX_ALIAS_DEPTH) {
      const declaration = checker.getSymbolAtLocation(value)?.declarations?.[0];
      if (declaration && ts.isVariableDeclaration(declaration)) {
        if (requireImmutableAlias && !(declaration.parent.flags & ts.NodeFlags.Const)) return;
        if (declaration.initializer)
          return outsideInput(declaration.initializer, checker, depth + 1, requireImmutableAlias);
      }
      if (declaration && ts.isBindingElement(declaration)) return destructuredRequestField(declaration, checker, depth);
    }
  }

  function hasBuiltInLength(type: TypeAdapter, checker: CheckerAdapter): boolean {
    return (
      (type.flags & ts.TypeFlags.StringLike) !== 0 || checker.isArrayType(type) || checker.isTupleType?.(type) === true
    );
  }

  function lengthBinding(element: BindingElement, checker: CheckerAdapter): boolean {
    const property = element.propertyName ?? (ts.isIdentifier(element.name) ? element.name : undefined);
    if (staticPropertyName(property) === 'length') return true;
    if (!property || !ts.isComputedPropertyName(property)) return false;
    const key = unwrapExpression(property.expression);
    if (!ts.isIdentifier(key)) return false;
    const declaration = checker.getSymbolAtLocation(key)?.declarations?.[0];
    if (!declaration || !ts.isVariableDeclaration(declaration) || !declaration.initializer) return false;
    if (!(declaration.parent.flags & ts.NodeFlags.Const)) return false;
    const initializer = unwrapExpression(declaration.initializer);
    return ts.isStringLiteralLike(initializer) && initializer.text === 'length';
  }

  function isNumericLengthField(element: BindingElement, checker: CheckerAdapter): boolean {
    if (!lengthBinding(element, checker)) return false;
    const sourceType = checker.getTypeAtLocation(element.parent);
    const length = checker.getTypeAtLocation(element.name);
    // Fixed-length tuples expose a numeric literal for length on both engines.
    return (
      (sourceType.isUnion()
        ? sourceType.types?.every((member) => hasBuiltInLength(member, checker)) === true
        : hasBuiltInLength(sourceType, checker)) ||
      (length.isNumberLiteral() && Number.isSafeInteger(length.value))
    );
  }

  // `const { raw } = req.body` and `const { body } = req`: a field taken from request input is request
  // input. Other kinds stay out, because a field of a file's text or of an environment string is not
  // the outside text itself.
  function destructuredRequestField(
    element: BindingElement,
    checker: CheckerAdapter,
    depth: number,
  ): OutsideInputKind | undefined {
    let root = element;
    while (true) {
      if (root.dotDotDotToken || !ts.isObjectBindingPattern(root.parent)) return;
      const owner = root.parent.parent;
      if (!ts.isBindingElement(owner)) break;
      root = owner;
    }
    const variable = root.parent.parent;
    if (!ts.isVariableDeclaration(variable) || !variable.initializer) return;
    if (!(variable.parent.flags & ts.NodeFlags.Const)) return;
    const source = unwrapExpression(variable.initializer);
    const field = staticPropertyName(root.propertyName ?? (ts.isIdentifier(root.name) ? root.name : undefined));
    if (isNumericLengthField(element, checker)) return;
    if (ts.isIdentifier(source)) {
      const parameter = checker.getSymbolAtLocation(source)?.declarations?.find(ts.isParameter);
      if (parameter && hasRequestDecorator(parameter)) return 'request';
      if (parameter && REQUEST_OBJECT.test(source.text))
        return field !== undefined && REQUEST_MEMBERS.has(field) ? 'request' : undefined;
    }
    return outsideInput(source, checker, depth + 1, true) === 'request' ? 'request' : undefined;
  }

  return outsideInput;
}
