import { ts } from '../../shared/analysis/compiler.js';
import { literalValues, unwrapAwaited as unwrap } from './literals.js';
import { isSensitiveKey } from './storage-keys.js';
import type { CallExpression, Expression, ObjectLiteralElementLike, PropertyAssignment } from 'typescript';

function propertyKey(property: ObjectLiteralElementLike): string | undefined {
  const name = property.name;
  return name && (ts.isIdentifier(name) || ts.isStringLiteralLike(name)) ? name.text : undefined;
}

function wildcardTargetOrigin(call: CallExpression) {
  const argument = call.arguments[1] && unwrap(call.arguments[1]);
  if (!argument) return false;
  if (ts.isStringLiteralLike(argument)) return argument.text === '*';
  if (!ts.isObjectLiteralExpression(argument)) return false;
  const targetOrigin = argument.properties.find(
    (property): property is PropertyAssignment =>
      ts.isPropertyAssignment(property) && propertyKey(property) === 'targetOrigin',
  );
  const value = targetOrigin && unwrap(targetOrigin.initializer);
  return !!value && ts.isStringLiteralLike(value) && value.text === '*';
}

function hasSensitivePropertyName(member: Expression): boolean {
  const property = member.parent;
  if (!ts.isPropertyAssignment(property) && !ts.isShorthandPropertyAssignment(property)) return false;
  const key = propertyKey(property);
  return key !== undefined && isSensitiveKey(key);
}

function carriesSensitiveKey(message: Expression | undefined): boolean {
  const pending = message ? [message] : [];
  for (let value = pending.pop(); value; value = pending.pop()) {
    const payload = unwrap(value);
    if (!ts.isObjectLiteralExpression(payload) && !ts.isArrayLiteralExpression(payload)) continue;
    // Reading the payload can invoke a getter. Its body isn't a serialized value.
    if (
      ts.isObjectLiteralExpression(payload) &&
      payload.properties.some(
        (property) => ts.isGetAccessorDeclaration(property) && isSensitiveKey(propertyKey(property) ?? ''),
      )
    )
      return true;
    // Follow only serialized literal values, excluding overwritten fields and method bodies.
    for (const member of literalValues(payload)) {
      if (hasSensitivePropertyName(member)) return true;
      pending.push(member);
    }
  }
  return false;
}

export { carriesSensitiveKey, propertyKey, wildcardTargetOrigin };
