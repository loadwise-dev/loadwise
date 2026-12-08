// Pino redacts paths on the child bindings using the effective settings of each possible logger.
import { ts } from '../../performance/engine/compiler.js';
import { effectiveProperty, unwrapExpression } from '../../shared/analysis/ast-semantics.js';
import { loggerOptionValues, optionObject } from '../../shared/analysis/logger-options.js';
import type { CallExpression, Expression } from 'typescript';
import type { CheckerAdapter } from '../../shared/types.js';

// The `paths` of `redact: { paths, censor }`, or the redact value itself.
function redactPaths(value: Expression, checker: CheckerAdapter): Expression | undefined {
  const redact = optionObject(value, checker);
  if (!redact || !ts.isObjectLiteralExpression(redact)) return redact;
  const property = effectiveProperty(redact, 'paths', {
    guardSpreadGetters: true,
    resolveSpread: (expression) => optionObject(expression, checker),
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

// A redacted property also hides its descendants. Wildcards match a segment at their own depth.
function coversPath(value: Expression, binding: readonly string[] | undefined, checker: CheckerAdapter): boolean {
  const paths = redactPaths(value, checker);
  if (!paths || !ts.isArrayLiteralExpression(paths)) return true;
  return paths.elements.some((element) => {
    const path = unwrapExpression(element);
    if (!ts.isStringLiteralLike(path)) return true;
    const segments = pathSegments(path.text);
    if (!segments) return false;
    if (!binding) return segments.length === 1 && segments[0] === '*';
    return (
      segments.length <= binding.length &&
      segments.every((segment, index) => segment === '*' || segment === binding[index])
    );
  });
}

function redactionCovers(call: CallExpression, path: readonly string[] | undefined, checker: CheckerAdapter): boolean {
  if (path?.length === 0) return true;
  const values = loggerOptionValues(call, 'redact', checker);
  // A known unredacted branch is enough to retain the finding, even if another branch is opaque.
  return (
    values.length > 0 &&
    values.every((value) => value === 'unknown' || (value !== undefined && coversPath(value, path, checker)))
  );
}

export { redactionCovers };
