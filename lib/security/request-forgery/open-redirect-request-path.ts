// A redirect target that starts with the request's own path stays on this site when something fixed comes
// before it or the matched route begins with a literal segment. These checks recognise that shape.
import { ts } from '../../shared/analysis/compiler.js';
import { hasBitFlag } from '../../shared/analysis/ast-helpers.js';
import { importedFrom } from '../bindings.js';
import { strip } from './shared.js';
import { isUrlConstructor } from '../taint/url-parts.js';
import { beginsLocalPath } from '../taint/url-concatenation.js';
import { step } from '../taint/trace-nodes.js';
import { isHandlerRequestParameter, routeStartsWithFixedSegment } from './route-prefix.js';
import type { Expression, Node, ParameterDeclaration, SourceFile } from 'typescript';
import type { CheckerAdapter, SecurityRuleContext, Trace } from '../../shared/types.js';

const requestPathLabel = /\.(?:path|pathname|originalUrl)$/;
// Both parts of a split URL have the same source. Only the first binding carries the path.
function usesRequestPathBinding(trace: Trace): boolean {
  const source = trace.sourceNode;
  if (!ts.isPropertyAccessExpression(source) || source.name.text !== 'url' || !ts.isIdentifier(source.expression))
    return false;
  const member = source.parent;
  if (!ts.isPropertyAccessExpression(member) || member.name.text !== 'split') return false;
  const split = member.parent;
  if (!ts.isCallExpression(split) || split.expression !== member) return false;
  const [separator] = split.arguments;
  if (!separator || !ts.isStringLiteralLike(separator) || separator.text !== '?') return false;
  const declaration = split.parent;
  if (!ts.isVariableDeclaration(declaration) || !ts.isArrayBindingPattern(declaration.name)) return false;
  const [first] = declaration.name.elements;
  if (
    !first ||
    !ts.isBindingElement(first) ||
    !ts.isIdentifier(first.name) ||
    first.dotDotDotToken ||
    first.initializer
  )
    return false;
  const origin = step(source);
  const binding = step(first);
  const index = trace.steps.findIndex(
    ({ line, file, text }) => line === origin.line && file === origin.file && text === origin.text,
  );
  const next = trace.steps[index + 1];
  return index >= 0 && next?.line === binding.line && next.file === binding.file && next.text === binding.text;
}

const requestPathFields = new Set(['url', 'originalUrl', 'path']);
const requestUrlFields = new Set(['url', 'nextUrl']);
// Request types whose `.url` is the incoming request's own URL, by the module that exports them.
const incomingRequestTypes: Readonly<Record<string, ReadonlySet<string>>> = {
  express: new Set(['Request']),
  'next/server': new Set(['NextRequest']),
  fastify: new Set(['FastifyRequest']),
  undici: new Set(['Request']),
};

// The value a target begins with: the left end of a `+` chain, or the first value of a template
// with an empty head. That value alone decides the host.
function leadingOperand(target: Expression): Expression {
  const value = strip(target);
  if (ts.isBinaryExpression(value) && value.operatorToken.kind === ts.SyntaxKind.PlusToken)
    return leadingOperand(value.left);
  if (ts.isTemplateExpression(value) && value.head.text === '')
    return leadingOperand(value.templateSpans[0].expression);
  return value;
}

// `lead` is the request path itself: the source expression, a const holding it, or the first
// binding of `const [path] = req.url.split('?')`. A substring such as `split('next=')[1]` is not.
function isUnchangedRequestPath(lead: Expression, source: Node, checker: CheckerAdapter): boolean {
  if (lead === source) return true;
  if (!ts.isIdentifier(lead)) return false;
  const declaration = checker.getSymbolAtLocation(lead)?.valueDeclaration;
  if (declaration && ts.isVariableDeclaration(declaration))
    return hasBitFlag(declaration.parent.flags, ts.NodeFlags.Const) && strip(declaration.initializer) === source;
  if (!declaration || !ts.isBindingElement(declaration) || !ts.isArrayBindingPattern(declaration.parent)) return false;
  const split = source.parent.parent;
  const binding = declaration.parent.parent;
  return (
    declaration.parent.elements[0] === declaration &&
    ts.isVariableDeclaration(binding) &&
    strip(binding.initializer) === split &&
    isPathSplit(split)
  );
}

// `url.split('?')` or `url.split('#')`: the first part is the whole path. Splitting on `/` leaves an
// empty first part, so whatever follows it chooses the destination.
function isPathSplit(call: Node): boolean {
  if (!ts.isCallExpression(call) || !ts.isPropertyAccessExpression(call.expression)) return false;
  const separator = call.arguments[0] && strip(call.arguments[0]);
  return (
    call.expression.name.text === 'split' &&
    separator !== undefined &&
    ts.isStringLiteralLike(separator) &&
    (separator.text === '?' || separator.text === '#')
  );
}

// The request's own path, read unchanged from the handler's request parameter, begins with the first
// segment of the route that matched it, so a fixed literal segment keeps the redirect on this site.
function isOwnRoutePath(site: Node, target: Expression, trace: Trace, context: SecurityRuleContext): boolean {
  if (!usesRequestPathBinding(trace) && !requestPathLabel.test(trace.label)) return false;
  const source = trace.sourceNode;
  if (!ts.isPropertyAccessExpression(source) || !requestPathFields.has(source.name.text)) return false;
  if (!isUnchangedRequestPath(leadingOperand(target), source, context.checker)) return false;
  return routeStartsWithFixedSegment(site, strip(source.expression), context.checker);
}

// A parameter that holds the incoming request: typed as a `Request`/`NextRequest`, or the request
// parameter of a route handler. Any other parameter's `.url` can be caller data.
function isRequestParameter(parameter: ParameterDeclaration, checker: CheckerAdapter): boolean {
  return isIncomingRequestType(parameter.type, checker) || isHandlerRequestParameter(parameter, checker);
}

// `Request` from express or undici, `NextRequest`, `FastifyRequest`, `express.Request`, or the
// global Fetch `Request` declared by the TypeScript or Node type libraries. A project's own type of
// the same name is not.
function isIncomingRequestType(type: Node | undefined, checker: CheckerAdapter): boolean {
  if (!type || !ts.isTypeReferenceNode(type)) return false;
  const name = type.typeName;
  const local = ts.isIdentifier(name) ? name : name.left;
  const exported = ts.isIdentifier(name) ? undefined : name.right.text;
  const binding = ts.isIdentifier(local) ? importedFrom(local, checker) : undefined;
  if (binding) {
    const typeName = exported ?? binding.exported;
    return (
      (exported ? binding.exported === '*' || binding.exported === 'default' : true) &&
      typeName !== undefined &&
      incomingRequestTypes[binding.module]?.has(typeName) === true
    );
  }
  if (!ts.isIdentifier(name) || name.text !== 'Request') return false;
  const declarations = checker.getSymbolAtLocation(name)?.declarations ?? [];
  return declarations.length > 0 && declarations.every((declaration) => isTypeLibraryFile(declaration.getSourceFile()));
}

function isTypeLibraryFile(file: SourceFile): boolean {
  return (
    file.isDeclarationFile &&
    /(?:^|[/\\])(?:lib\.[\w.]+\.d\.ts|node_modules[/\\](?:typescript|@types[/\\]node|undici-types)[/\\].*)$/.test(
      file.fileName,
    )
  );
}

// `new URL('/login?next=...', req.url)`: a path resolved against the handler's own request URL keeps
// the request's origin, so the visitor's browser (not the caller) chose that host. A whole request
// value as the first argument can still be an absolute URL, so only a path prefix qualifies.
function isPathOnRequestOrigin(target: Expression, context: SecurityRuleContext): boolean {
  const value = strip(target);
  if (!ts.isNewExpression(value) || value.arguments?.length !== 2) return false;
  if (!isUrlConstructor(strip(value.expression), context.checker)) return false;
  const [input, base] = value.arguments;
  const origin = strip(base);
  if (!ts.isPropertyAccessExpression(origin) || !requestUrlFields.has(origin.name.text)) return false;
  const receiver = strip(origin.expression);
  const declaration = ts.isIdentifier(receiver)
    ? context.checker.getSymbolAtLocation(receiver)?.valueDeclaration
    : undefined;
  if (!declaration || !ts.isParameter(declaration) || !isRequestParameter(declaration, context.checker)) return false;
  const control = context.taint.urlControl(input);
  return startsAsLocalPath(input) && (!control || (control.part === 'path' && !control.rawPathname));
}

// A literal or template that begins with `/` and not `//` or `/\`, which a browser reads as a host.
// A lone `/` is the site root, or a separator before a value the caller checks separately.
function startsAsLocalPath(input: Expression): boolean {
  const value = strip(input);
  const text = ts.isStringLiteralLike(value)
    ? value.text
    : ts.isTemplateExpression(value)
      ? value.head.text
      : undefined;
  return text !== undefined && (text === '/' || beginsLocalPath(text));
}

// The request path names this site only when something fixed comes before it, or when the matched
// route begins with a literal segment. Otherwise `GET //evil.example/x` makes the path itself a
// protocol-relative URL, so `res.redirect(req.path + '/')` leaves the site.
function requestPathStartsOnSite(node: Node, target: Expression, trace: Trace, context: SecurityRuleContext): boolean {
  const lead = leadingOperand(target);
  // `https://www.${host}${path}` or `'/base' + path`: literal text is the first thing in the target.
  if (ts.isStringLiteralLike(lead) || ts.isTemplateExpression(lead)) return true;
  if (!context.taint.trace(lead, 'redirect')) return true;
  const source = trace.sourceNode;
  return (
    ts.isPropertyAccessExpression(source) &&
    routeStartsWithFixedSegment(node, strip(source.expression), context.checker)
  );
}

export { isOwnRoutePath, isPathOnRequestOrigin, requestPathLabel, requestPathStartsOnSite, usesRequestPathBinding };
