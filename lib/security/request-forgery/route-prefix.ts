// Whether the route that serves a request handler starts with a fixed literal path segment, so the
// request's own path begins with `/` and that segment and cannot name another host. A first segment
// that is a parameter, wildcard or pattern, or a prefix that cannot be resolved to a string, says
// nothing.
import { ts } from '../../shared/analysis/compiler.js';
import { hasBitFlag } from '../../shared/analysis/ast-helpers.js';
import { importedFrom } from '../bindings.js';
import { strip } from './shared.js';
import type { Expression, Node, ParameterDeclaration } from 'typescript';
import type { CheckerAdapter, SymbolAdapter } from '../../shared/types.js';

const nestRequestDecorators = new Set(['Req', 'Request']);
const nestRouteDecorators = new Set(['Get', 'Post', 'Put', 'Patch', 'Delete', 'All', 'Head', 'Options']);
// Not `use`: a middleware sees the path with its mount point removed.
const expressRouteMethods = new Set(['get', 'post', 'put', 'patch', 'delete', 'all', 'head', 'options']);
const MAX_ALIAS_DEPTH = 4;

// The string an expression always holds: a literal, a const initialised with one, or a string enum
// member, followed across imports.
function literalString(expression: Expression | undefined, checker: CheckerAdapter, depth = 0): string | undefined {
  const value = strip(expression);
  if (!value || depth > MAX_ALIAS_DEPTH) return;
  if (ts.isStringLiteralLike(value)) return value.text;
  const reference = ts.isPropertyAccessExpression(value) ? value.name : ts.isIdentifier(value) ? value : undefined;
  if (!reference) return;
  let symbol: SymbolAdapter | undefined = checker.getSymbolAtLocation(reference);
  if (symbol && hasBitFlag(symbol.flags, ts.SymbolFlags.Alias)) symbol = checker.getAliasedSymbol(symbol);
  const declaration = symbol?.valueDeclaration;
  if (declaration && ts.isEnumMember(declaration)) return literalString(declaration.initializer, checker, depth + 1);
  if (
    declaration &&
    ts.isVariableDeclaration(declaration) &&
    hasBitFlag(declaration.parent.flags, ts.NodeFlags.Const) &&
    ts.isIdentifier(declaration.name)
  )
    return literalString(declaration.initializer, checker, depth + 1);
}

const segmentsOf = (path: string) => path.split('/').filter((segment) => segment !== '');

// A literal segment: not a `:param`, a `*` wildcard or a `(pattern)` group, and with nothing that
// reads as a backslash or an encoded separator.
function isFixedSegment(segment: string): boolean {
  return /^[\w.~-][\w.~-]*$/.test(segment) && !segment.startsWith(':');
}

function decoratorArgument(declaration: Node, names: ReadonlySet<string>, checker: CheckerAdapter) {
  for (const decorator of ts.canHaveDecorators(declaration) ? (ts.getDecorators(declaration) ?? []) : []) {
    const call = decorator.expression;
    if (!ts.isCallExpression(call) || !ts.isIdentifier(call.expression)) continue;
    const binding = importedFrom(call.expression, checker);
    if (binding?.module === '@nestjs/common' && binding.exported && names.has(binding.exported))
      return { name: binding.exported, call };
  }
}

function nestFirstSegmentFixed(method: Node, checker: CheckerAdapter): boolean {
  const route = decoratorArgument(method, nestRouteDecorators, checker);
  const controller = ts.isClassLike(method.parent)
    ? decoratorArgument(method.parent, new Set(['Controller']), checker)
    : undefined;
  if (!route || !controller) return false;
  const [controllerArgument] = controller.call.arguments;
  const [routeArgument] = route.call.arguments;
  let controllerPath: string | undefined = '';
  if (controllerArgument) {
    const value = strip(controllerArgument);
    controllerPath = ts.isObjectLiteralExpression(value)
      ? literalString(
          value.properties
            .filter(ts.isPropertyAssignment)
            .find((property) => ts.isIdentifier(property.name) && property.name.text === 'path')?.initializer,
          checker,
        )
      : literalString(value, checker);
  }
  if (controllerPath === undefined) return false;
  const routePath = routeArgument ? literalString(routeArgument, checker) : '';
  if (routePath === undefined) return false;
  const [first] = segmentsOf(`${controllerPath}/${routePath}`);
  return first !== undefined && isFixedSegment(first);
}

function expressRouteCall(handler: Node) {
  const call = handler.parent;
  if (!ts.isCallExpression(call) || !ts.isPropertyAccessExpression(call.expression)) return;
  return expressRouteMethods.has(call.expression.name.text) ? call : undefined;
}

function expressFirstSegmentFixed(handler: Node): boolean {
  const call = expressRouteCall(handler);
  if (!call) return false;
  const [path] = call.arguments;
  if (!path || path === handler) return false;
  // Koa and Express also take a list of paths; every one must begin with a literal segment.
  const paths = ts.isArrayLiteralExpression(path) ? [...path.elements] : [path];
  return paths.length > 0 && paths.every((item) => ts.isStringLiteralLike(item) && startsWithFixedSegment(item.text));
}

function startsWithFixedSegment(path: string): boolean {
  const [first] = segmentsOf(path);
  return first !== undefined && isFixedSegment(first);
}

// The request object of a route handler: an Express route callback's first parameter, or a Nest
// handler parameter decorated with `@Req()`. Other parameters (`@Query()`, `@Body()`) carry user data.
function isHandlerRequestParameter(parameter: ParameterDeclaration, checker: CheckerAdapter): boolean {
  const handler = parameter.parent;
  if (ts.isMethodDeclaration(handler))
    return decoratorArgument(parameter, nestRequestDecorators, checker) !== undefined;
  return ts.isFunctionLike(handler) && handler.parameters[0] === parameter && expressRouteCall(handler) !== undefined;
}

// The handler function that `node` runs in and whose route begins with a fixed segment, when it
// is the function that owns the request parameter `request`.
function routeStartsWithFixedSegment(node: Node, request: Node, checker: CheckerAdapter): boolean {
  const requestSymbol = ts.isIdentifier(request) ? checker.getSymbolAtLocation(request) : undefined;
  const declaration = requestSymbol?.valueDeclaration;
  if (!declaration || !ts.isParameter(declaration) || !isHandlerRequestParameter(declaration, checker)) return false;
  const handler = ts.isFunctionLike(declaration.parent) ? declaration.parent : undefined;
  if (!handler || !ts.findAncestor(node, (ancestor) => ancestor === handler)) return false;
  return ts.isMethodDeclaration(handler) ? nestFirstSegmentFixed(handler, checker) : expressFirstSegmentFixed(handler);
}

export { routeStartsWithFixedSegment, literalString, isHandlerRequestParameter };
