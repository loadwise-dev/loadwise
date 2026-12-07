// A URL whose parsed host passed a fixed allowlist before the sink:
//   let host = ''; try { host = new URL(String(target)).hostname } catch { return }
//   if (!/^(api\.example\.com|cdn\.example\.com)$/.test(host)) return;
//   redirect(target);
// The guard parses the same value the sink uses, through `const` aliases and `String(...)`, and the
// allowlist names whole hosts, so a link cannot pick another site.
import { ts } from '../../performance/engine/compiler.js';
import { constInitializer, isUnshadowedGlobal } from '../../shared/analysis/ast-semantics.js';
import { isUnmodifiedList } from '../taint/filename-guard.js';
import { isGuardedByCondition } from '../taint/guards.js';
import { isUrlConstructor } from '../taint/url-parts.js';
import { strip, scopeOf } from './shared.js';
import type { Expression, Identifier, NewExpression, Node, VariableDeclaration } from 'typescript';
import type { CheckerAdapter, SymbolAdapter } from '../../shared/types.js';

const hostFields = new Set(['hostname', 'host', 'origin']);
// `^host$` or `^(host|host)$` where each host is letters, digits, `-` and escaped dots.
const fixedHostAlternation = /^\^(?:(?:\(\?:|\()((?:[\w-]|\\\.)+(?:\|(?:[\w-]|\\\.)+)*)\)|((?:[\w-]|\\\.)+))\$$/;

/** The binding a value is read from, and the aliases it was copied through. */
interface ValueRoot {
  symbol: SymbolAdapter;
  declaration: Node;
  checkpoints: Node[];
}

// `String(value)`: the URL parser and HTTP clients convert a non-string target to the same text.
function stringArgument(node: Expression, checker: CheckerAdapter): Expression | undefined {
  if (!ts.isCallExpression(node) || node.arguments.length !== 1) return;
  return isUnshadowedGlobal(strip(node.expression), 'String', checker) ? node.arguments[0] : undefined;
}

function valueRoot(node: Expression, checker: CheckerAdapter, checkpoints: Node[] = []): ValueRoot | undefined {
  const value = strip(node);
  const converted = stringArgument(value, checker);
  if (converted) return valueRoot(converted, checker, checkpoints);
  if (!ts.isIdentifier(value)) return;
  const symbol = checker.getSymbolAtLocation(value);
  const declaration = symbol?.valueDeclaration;
  // `const a = b; const b = a;` would copy forever.
  if (!symbol || !declaration || checkpoints.includes(declaration)) return;
  const initializer = constInitializer(value, checker);
  const copied = initializer && valueRoot(initializer, checker, [...checkpoints, declaration]);
  return copied ?? { symbol, declaration, checkpoints };
}

function isWrite(node: Identifier, symbol: SymbolAdapter, checker: CheckerAdapter) {
  if (node.text !== symbol.name || !ts.isAssignmentTarget(node)) return false;
  const written = ts.isShorthandPropertyAssignment(node.parent)
    ? checker.getShorthandAssignmentValueSymbol(node.parent)
    : checker.getSymbolAtLocation(node);
  return written === symbol;
}

// Every write to the binding happens in its own function, before `position`.
function settledBefore(symbol: SymbolAdapter, declaration: Node, position: number, checker: CheckerAdapter) {
  if (ts.isVariableDeclaration(declaration) && declaration.parent.flags & ts.NodeFlags.Const) return true;
  const scope = scopeOf(declaration);
  return !(function visit(node: Node): boolean | undefined {
    if (ts.isIdentifier(node) && isWrite(node, symbol, checker))
      return node.getStart() >= position || scopeOf(node) !== scope;
    return ts.forEachChild(node, visit);
  })(scope);
}

// A loop around the sink that does not also hold the declaration could reuse a value from an earlier
// iteration.
function loopBetween(declaration: Node, sink: Node) {
  for (let node = sink.parent; node; node = node.parent) {
    if (node.pos <= declaration.pos && declaration.end <= node.end) return false;
    if (ts.isIterationStatement(node, false)) return true;
  }
  return false;
}

// `new URL(value).hostname`, or `.hostname` of a `const` holding `new URL(value)`: the parsed value.
function parsedHostSource(node: Expression, checker: CheckerAdapter): NewExpression | undefined {
  const access = strip(node);
  if (!ts.isPropertyAccessExpression(access) || !hostFields.has(access.name.text)) return;
  let parsed = strip(access.expression);
  if (ts.isIdentifier(parsed)) {
    const symbol = checker.getSymbolAtLocation(parsed);
    const initializer = constInitializer(parsed, checker);
    const declaration = symbol?.valueDeclaration;
    if (!symbol || !initializer || !declaration || !settledFields(symbol, declaration, checker)) return;
    parsed = initializer;
  }
  if (!ts.isNewExpression(parsed) || parsed.arguments?.length !== 1) return;
  return isUrlConstructor(strip(parsed.expression), checker) ? parsed : undefined;
}

// No `url.hostname = ...` can replace the parsed host.
function settledFields(symbol: SymbolAdapter, declaration: Node, checker: CheckerAdapter) {
  return !(function visit(node: Node): boolean | undefined {
    if (ts.isPropertyAccessExpression(node) || ts.isElementAccessExpression(node)) {
      const receiver = strip(node.expression);
      if (ts.isIdentifier(receiver) && checker.getSymbolAtLocation(receiver) === symbol && ts.isAssignmentTarget(node))
        return true;
    }
    return ts.forEachChild(node, visit);
  })(scopeOf(declaration));
}

/** The value parsed into the guarded host, and what the host holds if no parse ran. */
interface HostValue {
  parses: NewExpression[];
  fallback?: string;
}

// The parses a host binding can hold at `sink`: a `const` of one parse, or a `let` that starts empty
// (or undefined) and is only ever assigned parses in its own function.
function hostValue(node: Expression, sink: Node, checker: CheckerAdapter): HostValue | undefined {
  const direct = parsedHostSource(node, checker);
  if (direct) return { parses: [direct] };
  const value = strip(node);
  if (!ts.isIdentifier(value)) return;
  const symbol = checker.getSymbolAtLocation(value);
  const declaration = symbol?.valueDeclaration;
  if (!symbol || !declaration || !ts.isVariableDeclaration(declaration)) return;
  if (declaration.parent.flags & ts.NodeFlags.Const) {
    const parse = declaration.initializer && parsedHostSource(declaration.initializer, checker);
    return parse && { parses: [parse] };
  }
  const initial = declaration.initializer && strip(declaration.initializer);
  if ((initial && !ts.isStringLiteralLike(initial)) || scopeOf(declaration) !== scopeOf(sink)) return;
  if (loopBetween(declaration, sink)) return;
  return hostWrites(symbol, declaration, value, checker, initial ? initial.text.toLowerCase() : 'undefined');
}

function hostWrites(
  symbol: SymbolAdapter,
  declaration: VariableDeclaration,
  guardRead: Node,
  checker: CheckerAdapter,
  fallback: string,
): HostValue | undefined {
  const scope = scopeOf(declaration);
  const parses: NewExpression[] = [];
  let unknownWrite = false;
  (function visit(node: Node): void {
    if (ts.isIdentifier(node) && isWrite(node, symbol, checker)) {
      const assignment = node.parent;
      const parse =
        ts.isBinaryExpression(assignment) &&
        assignment.operatorToken.kind === ts.SyntaxKind.EqualsToken &&
        assignment.left === node &&
        scopeOf(node) === scope &&
        node.getStart() < guardRead.getStart()
          ? parsedHostSource(assignment.right, checker)
          : undefined;
      if (parse) parses.push(parse);
      else unknownWrite = true;
    }
    ts.forEachChild(node, visit);
  })(scope);
  return unknownWrite || !parses.length ? undefined : { parses, fallback };
}

// The fixed hosts a regex literal accepts, or undefined when it can match anything else.
function regexHosts(node: Expression, checker: CheckerAdapter): string[] | undefined {
  let regex = strip(node);
  if (ts.isIdentifier(regex)) regex = constInitializer(regex, checker) ?? regex;
  if (!ts.isRegularExpressionLiteral(regex)) return;
  const literal = regex.text;
  const end = literal.lastIndexOf('/');
  if (!/^i?$/.test(literal.slice(end + 1))) return;
  const match = fixedHostAlternation.exec(literal.slice(1, end));
  const alternatives = match?.[1] ?? match?.[2];
  return alternatives?.split('|').map((host) => host.replaceAll('\\.', '.').toLowerCase());
}

function literalList(node: Expression, checker: CheckerAdapter): string[] | undefined {
  let list = strip(node);
  if (ts.isIdentifier(list)) {
    const initializer = constInitializer(list, checker);
    if (!initializer || !isUnmodifiedList(list, checker)) return;
    list = initializer;
  }
  if (ts.isNewExpression(list) && isUnshadowedGlobal(strip(list.expression), 'Set', checker))
    list = list.arguments?.length === 1 ? strip(list.arguments[0]) : list;
  if (!ts.isArrayLiteralExpression(list)) return;
  const hosts = list.elements.map((element) => (ts.isStringLiteralLike(element) ? element.text : undefined));
  return hosts.every((host) => host !== undefined) ? hosts.map((host) => host.toLowerCase()) : undefined;
}

/** A condition that, when it has `truth`, pins `subject` to one of `allowed`. */
interface Allowlist {
  subject: Expression;
  allowed: string[];
}

function allowlistCheck(condition: Expression, truth: boolean, checker: CheckerAdapter): Allowlist | undefined {
  if (ts.isCallExpression(condition) && condition.arguments.length === 1 && truth) {
    const callee = strip(condition.expression);
    if (!ts.isPropertyAccessExpression(callee)) return;
    const [subject] = condition.arguments;
    const method = callee.name.text;
    const allowed =
      method === 'test'
        ? regexHosts(callee.expression, checker)
        : method === 'has' || method === 'includes'
          ? literalList(callee.expression, checker)
          : undefined;
    return allowed && { subject, allowed };
  }
  if (!ts.isBinaryExpression(condition)) return;
  const equality = truth ? ts.SyntaxKind.EqualsEqualsEqualsToken : ts.SyntaxKind.ExclamationEqualsEqualsToken;
  if (condition.operatorToken.kind !== equality) return;
  const [left, right] = [strip(condition.left), strip(condition.right)];
  if (ts.isStringLiteralLike(right)) return { subject: left, allowed: [right.text.toLowerCase()] };
  if (ts.isStringLiteralLike(left)) return { subject: right, allowed: [left.text.toLowerCase()] };
}

function isParsedHostAllowlisted(sink: Node, target: Expression, checker: CheckerAdapter): boolean {
  const used = valueRoot(target, checker);
  if (!used) return false;
  return isGuardedByCondition(sink, (condition, truth) => {
    const check = allowlistCheck(condition, truth, checker);
    const host = check && hostValue(check.subject, sink, checker);
    if (!check || !host || (host.fallback !== undefined && check.allowed.includes(host.fallback))) return false;
    return host.parses.every((parse) => {
      const parsed = parse.arguments?.[0] && valueRoot(parse.arguments[0], checker);
      if (!parsed || parsed.symbol !== used.symbol) return false;
      const checkpoints = [parse, ...parsed.checkpoints, ...used.checkpoints];
      const first = Math.min(...checkpoints.map((node) => node.getStart()));
      return settledBefore(used.symbol, used.declaration, first, checker);
    });
  });
}

export { isParsedHostAllowlisted };
