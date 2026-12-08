// Pino redacts paths on the child bindings using the effective settings of each possible logger.
import { ts } from '../../performance/engine/compiler.js';
import { constInitializer, effectiveProperty, unwrapExpression } from '../../shared/analysis/ast-semantics.js';
import { loggerOptionValues, optionObject, optionSpread } from '../../shared/analysis/logger-options.js';
import type { ArrayLiteralExpression, CallExpression, Expression } from 'typescript';
import type { CheckerAdapter } from '../../shared/types.js';

type BindingPath = readonly (string | undefined)[];

// The `paths` of `redact: { paths, censor }`, or the redact value itself.
function redactPaths(value: Expression, checker: CheckerAdapter): Expression | undefined {
  const redact = optionObject(value, checker);
  if (!redact || !ts.isObjectLiteralExpression(redact)) return redact;
  const property = effectiveProperty(redact, 'paths', {
    guardSpreadGetters: true,
    resolveSpread: (expression) => optionSpread(expression, checker),
  });
  if (!property || property === 'unknown') return;
  if (ts.isPropertyAssignment(property)) return optionObject(property.initializer, checker);
  if (ts.isShorthandPropertyAssignment(property)) return optionObject(property.name, checker);
}

function pathSegments(text: string): string[] | undefined {
  const plain = /(?:[$\w]+|\*)/y;
  const bracket = /\[(?:"([^"\\]*)"|'([^'\\]*)'|(\d+|\*))\]/y;
  const segments: string[] = [];
  let offset = 0;
  while (offset < text.length) {
    if (text[offset] === '[') {
      bracket.lastIndex = offset;
      const match = bracket.exec(text);
      if (!match) return;
      segments.push(match[1] ?? match[2] ?? match[3]);
      offset = bracket.lastIndex;
    } else {
      if (offset !== 0 && text[offset++] !== '.') return;
      plain.lastIndex = offset;
      const match = plain.exec(text);
      if (!match) return;
      segments.push(match[0]);
      offset = plain.lastIndex;
    }
  }
  return segments.length ? segments : undefined;
}

const maxPathResolutionDepth = 6;

// A redacted property also hides its descendants. Wildcards match a segment at their own depth.
function pathMatches(text: string, binding: BindingPath | undefined): boolean {
  const segments = pathSegments(text);
  if (!segments) return false;
  if (!binding) return segments.length === 1 && segments[0] === '*';
  return (
    segments.length <= binding.length &&
    segments.every((segment, index) => segment === '*' || segment === binding[index])
  );
}

function redactionPathValue(element: Expression, checker: CheckerAdapter): Expression {
  let value = unwrapExpression(element);
  for (let depth = 0; depth < maxPathResolutionDepth && ts.isIdentifier(value); depth++) {
    const initializer = constInitializer(value, checker);
    if (!initializer) break;
    value = initializer;
  }
  return value;
}

function arrayCoversPath(
  paths: ArrayLiteralExpression,
  binding: BindingPath | undefined,
  checker: CheckerAdapter,
  depth: number,
): boolean {
  return paths.elements.some((element) => {
    if (ts.isSpreadElement(element)) {
      const spread = optionObject(element.expression, checker);
      if (!spread || !ts.isArrayLiteralExpression(spread) || depth >= maxPathResolutionDepth) return true;
      return arrayCoversPath(spread, binding, checker, depth + 1);
    }
    const path = redactionPathValue(element, checker);
    return !ts.isStringLiteralLike(path) || pathMatches(path.text, binding);
  });
}

function coversPath(value: Expression, binding: BindingPath | undefined, checker: CheckerAdapter): boolean {
  const paths = redactPaths(value, checker);
  return !paths || !ts.isArrayLiteralExpression(paths) || arrayCoversPath(paths, binding, checker, 0);
}

function redactionCovers(call: CallExpression, path: BindingPath | undefined, checker: CheckerAdapter): boolean {
  if (path?.length === 0) return true;
  const values = loggerOptionValues(call, 'redact', checker);
  // A known unredacted branch is enough to retain the finding, even if another branch is opaque.
  return (
    values.length > 0 &&
    values.every((value) => value === 'unknown' || (value !== undefined && coversPath(value, path, checker)))
  );
}

export { redactionCovers };
export type { BindingPath };
