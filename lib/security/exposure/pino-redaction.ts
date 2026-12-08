// Whether pino's `redact` option, set on a child logger or any logger it descends from, may censor a
// secret bound into `child(...)`.
import { ts } from '../../performance/engine/compiler.js';
import { constInitializer, staticPropertyName, unwrapExpression } from '../../shared/analysis/ast-semantics.js';
import { loggerOptionValues } from '../../shared/analysis/logger-options.js';
import type { CallExpression, Expression, Node } from 'typescript';
import type { CheckerAdapter } from '../../shared/types.js';

const pathSeparators = /[.[\]'"`]/;

function resolved(expression: Expression, checker: CheckerAdapter): Expression {
  const value = unwrapExpression(expression);
  return ts.isIdentifier(value) ? (constInitializer(value, checker) ?? value) : value;
}

// The `paths` of `redact: { paths, censor }`, or the redact value itself.
function redactPaths(value: Expression, checker: CheckerAdapter): Expression | undefined {
  const redact = resolved(value, checker);
  if (!ts.isObjectLiteralExpression(redact)) return redact;
  let paths: Expression | undefined;
  for (const property of redact.properties) {
    if (ts.isSpreadAssignment(property) || staticPropertyName(property.name) === undefined) return;
    if (staticPropertyName(property.name) !== 'paths') continue;
    if (!ts.isPropertyAssignment(property)) return;
    paths = property.initializer;
  }
  return paths && resolved(paths, checker);
}

// A path covers a binding when its last segment names one of the keys holding the secret, or is a
// wildcard; a path list that cannot be read covers everything.
function coversKeys(value: Expression, keys: readonly string[], checker: CheckerAdapter): boolean {
  const paths = redactPaths(value, checker);
  if (!paths || !ts.isArrayLiteralExpression(paths)) return true;
  return paths.elements.some((element) => {
    const path = unwrapExpression(element);
    if (!ts.isStringLiteralLike(path)) return true;
    const last = path.text.split(pathSeparators).filter(Boolean).at(-1);
    return last === undefined || last === '*' || keys.includes(last);
  });
}

// The object keys between the bindings argument and the secret, as in `auth` and `token` for
// `child({ auth: { token } })`.
function bindingKeys(site: Node, root: Node): string[] {
  const keys: string[] = [];
  for (let node: Node | undefined = site; node && node !== root; node = node.parent) {
    if (ts.isPropertyAssignment(node) || ts.isShorthandPropertyAssignment(node)) {
      const key = staticPropertyName(node.name);
      if (key !== undefined) keys.push(key);
    }
    if (ts.isVariableDeclaration(node)) break;
  }
  return keys;
}

// Whether the `redact` option of the pino child created by `call`, or of a logger it descends from,
// may cover the secret at `site`. Options that cannot be read cover everything.
function redactionCovers(call: CallExpression, site: Node, checker: CheckerAdapter): boolean {
  const values = loggerOptionValues(call, 'redact', checker);
  if (values === undefined) return true;
  const keys = bindingKeys(site, call);
  return keys.length === 0 || values.some((value) => coversKeys(value, keys, checker));
}

export { redactionCovers };
