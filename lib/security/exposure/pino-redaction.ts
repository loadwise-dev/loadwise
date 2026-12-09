// Pino redacts paths on the child bindings using the effective settings of each possible logger.
import { ts } from '../../performance/engine/compiler.js';
import {
  constInitializer,
  directGetterValue,
  effectiveProperty,
  isUnshadowedGlobal,
  unwrapExpression,
} from '../../shared/analysis/ast-semantics.js';
import { loggerOptionValues, optionObject, optionSpread } from '../../shared/analysis/logger-options.js';
import type {
  ArrayLiteralExpression,
  CallExpression,
  Expression,
  ObjectLiteralElementLike,
  ObjectLiteralExpression,
} from 'typescript';
import type { CheckerAdapter } from '../../shared/types.js';

type BindingPath = readonly (string | undefined)[];

function propertyValue(property: ObjectLiteralElementLike, checker: CheckerAdapter): Expression | undefined {
  if (ts.isPropertyAssignment(property)) return optionObject(property.initializer, checker);
  if (ts.isShorthandPropertyAssignment(property)) return optionObject(property.name, checker);
  if (ts.isGetAccessorDeclaration(property)) {
    const value = directGetterValue(property);
    return value && optionObject(value, checker);
  }
}

function isReplacementLiteral(value: Expression): boolean {
  return (
    ts.isStringLiteralLike(value) ||
    ts.isNumericLiteral(value) ||
    value.kind === ts.SyntaxKind.TrueKeyword ||
    value.kind === ts.SyntaxKind.FalseKeyword ||
    value.kind === ts.SyntaxKind.NullKeyword
  );
}

function isSafeCensor(redact: ObjectLiteralExpression, checker: CheckerAdapter): boolean {
  const spreadOptions = {
    guardSpreadGetters: true,
    resolveSpread: (expression: Expression) => optionSpread(expression, checker),
    checker,
  };
  const remove = effectiveProperty(redact, 'remove', spreadOptions);
  if (remove && remove !== 'unknown' && propertyValue(remove, checker)?.kind === ts.SyntaxKind.TrueKeyword) return true;
  const censor = effectiveProperty(redact, 'censor', spreadOptions);
  if (!censor) return true;
  if (censor === 'unknown') return false;
  const value = propertyValue(censor, checker);
  if (!value) return false;
  if (isUnshadowedGlobal(value, 'undefined', checker)) return true;
  if (isReplacementLiteral(value)) return true;
  if (ts.isArrowFunction(value) || ts.isFunctionExpression(value)) {
    let returned: Expression | undefined;
    if (!ts.isBlock(value.body)) returned = unwrapExpression(value.body);
    else if (value.body.statements.length === 1 && ts.isReturnStatement(value.body.statements[0]))
      returned = value.body.statements[0].expression && unwrapExpression(value.body.statements[0].expression);
    return Boolean(returned && (isReplacementLiteral(returned) || isUnshadowedGlobal(returned, 'undefined', checker)));
  }
  return false;
}

// The `paths` of `redact: { paths, censor }`, or the redact value itself.
function redactPaths(value: Expression, checker: CheckerAdapter): Expression | undefined {
  const redact = optionObject(value, checker);
  if (!redact || !ts.isObjectLiteralExpression(redact)) return redact;
  const property = effectiveProperty(redact, 'paths', {
    guardSpreadGetters: true,
    resolveSpread: (expression) => optionSpread(expression, checker),
    checker,
  });
  if (!property || property === 'unknown') return;
  return propertyValue(property, checker);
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
  if (!binding || binding.length === 0) return segments.length === 1 && segments[0] === '*';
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
  const redact = optionObject(value, checker);
  if (redact && ts.isObjectLiteralExpression(redact) && !isSafeCensor(redact, checker)) return false;
  const paths = redactPaths(value, checker);
  return !paths || !ts.isArrayLiteralExpression(paths) || arrayCoversPath(paths, binding, checker, 0);
}

function redactionCovers(call: CallExpression, path: BindingPath | undefined, checker: CheckerAdapter): boolean {
  const values = loggerOptionValues(call, 'redact', checker);
  // A known unredacted branch is enough to retain the finding, even if another branch is opaque.
  return (
    values.length > 0 &&
    values.every((value) => value === 'unknown' || (value !== undefined && coversPath(value, path, checker)))
  );
}

export { redactionCovers };
export type { BindingPath };
