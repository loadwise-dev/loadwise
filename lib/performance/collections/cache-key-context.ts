import { ts } from '../../shared/analysis/compiler.js';
import {
  constInitializer,
  referencesOf,
  resolveImportedBinding,
  isUnshadowedGlobal,
} from '../../shared/analysis/ast-semantics.js';
import { typeParts, writtenBindings, unchangedConstant } from './collection-bindings.js';
import type { CheckerAdapter } from '../../shared/types.js';
import type { Expression, Identifier } from 'typescript';

function configuredList(list: Expression, checker: CheckerAdapter): boolean {
  if (ts.isPropertyAccessExpression(list)) {
    const binding = resolveImportedBinding(list.expression, checker);
    return !!binding && /(?:^|[/.-])config(?:\.[cm]?js|\.json)?$/i.test(binding.module);
  }
  const literal = ts.isIdentifier(list) ? unchangedConstant(list, checker)?.binding.initializer : list;
  return !!literal && ts.isArrayLiteralExpression(literal) && literal.elements.every(ts.isStringLiteralLike);
}

// Only the checked value and a literal fallback can reach the key. Checking a related
// resource lookup does not constrain the key used to cache the result.
function selectedValue(value: Expression, checker: CheckerAdapter): boolean {
  if (!ts.isConditionalExpression(value) || !ts.isStringLiteralLike(value.whenFalse)) return false;
  const test = value.condition;
  if (!ts.isCallExpression(test) || !ts.isPropertyAccessExpression(test.expression)) return false;
  const [argument] = test.arguments;
  return (
    test.expression.name.text === 'includes' &&
    test.arguments.length === 1 &&
    ts.isIdentifier(argument) &&
    ts.isIdentifier(value.whenTrue) &&
    argument.text === value.whenTrue.text &&
    configuredList(test.expression.expression, checker)
  );
}

function selectedPart(part: Expression, checker: CheckerAdapter): boolean {
  if (ts.isStringLiteralLike(part)) return true;
  if (!ts.isIdentifier(part)) return false;
  const initializer = constInitializer(part, checker);
  if (initializer) return selectedValue(initializer, checker);
  // A mutable value may be normalized in the same straight-line block before use.
  const owner = ts.findAncestor(part, ts.isVariableStatement);
  if (!owner || !ts.isBlock(owner.parent)) return false;
  const symbol = checker.getSymbolAtLocation(part);
  if (!symbol) return false;
  const target = writtenBindings(owner.parent, checker).reassigned.get(symbol);
  const assignment = target?.parent;
  return (
    !!assignment &&
    ts.isBinaryExpression(assignment) &&
    assignment.operatorToken.kind === ts.SyntaxKind.EqualsToken &&
    ts.isExpressionStatement(assignment.parent) &&
    assignment.parent.parent === owner.parent &&
    assignment.end <= owner.pos &&
    selectedValue(assignment.right, checker)
  );
}

function importedLocale(value: Expression, checker: CheckerAdapter): boolean {
  if (!ts.isBinaryExpression(value) || !ts.isStringLiteralLike(value.right)) return false;
  const operator = value.operatorToken.kind;
  if (operator !== ts.SyntaxKind.BarBarToken && operator !== ts.SyntaxKind.QuestionQuestionToken) return false;
  const setting = value.left;
  if (!ts.isPropertyAccessExpression(setting) || !/^(?:language|locale)$/.test(setting.name.text)) return false;
  if (!resolveImportedBinding(setting.expression, checker)) return false;
  // Imported objects may expose a per-request getter. Require a finite set of
  // strings after the fallback, including when the module has no declarations.
  const choices = typeParts(checker.getTypeAtLocation(value));
  return choices.length > 0 && choices.every((choice) => !!(choice.flags & ts.TypeFlags.StringLiteral));
}

// A private helper can look request-keyed even when its only input is an imported
// language setting. Keep the normal warning if the function escapes or has a raw caller.
function configuredLocaleFormatter(key: Identifier, checker: CheckerAdapter): boolean {
  const symbol = checker.getSymbolAtLocation(key);
  const parameter = symbol?.valueDeclaration;
  if (!parameter || !ts.isParameter(parameter) || !ts.isIdentifier(parameter.name)) return false;
  const fn = parameter.parent;
  if (
    !ts.isFunctionDeclaration(fn) ||
    !fn.name ||
    !fn.body ||
    !ts.isSourceFile(fn.parent) ||
    fn.parameters.length !== 1 ||
    parameter.dotDotDotToken ||
    parameter.initializer ||
    fn.modifiers?.some((modifier) => modifier.kind === ts.SyntaxKind.ExportKeyword)
  )
    return false;
  const formatsLocale = referencesOf(parameter.name, fn.body, checker).some((ref) => {
    const constructor = ref.parent;
    return (
      ts.isNewExpression(constructor) &&
      constructor.arguments?.[0] === ref &&
      ts.isPropertyAccessExpression(constructor.expression) &&
      isUnshadowedGlobal(constructor.expression.expression, 'Intl', checker)
    );
  });
  if (!formatsLocale) return false;
  const callers = referencesOf(fn.name, fn.parent, checker);
  return (
    callers.length > 0 &&
    !writtenBindings(fn.body, checker).reassigned.has(symbol) &&
    callers.every((ref) => {
      const call = ref.parent;
      return (
        ts.isCallExpression(call) &&
        call.expression === ref &&
        call.arguments.length === 1 &&
        importedLocale(call.arguments[0], checker)
      );
    })
  );
}

export function configuredCacheKey(key: Expression, checker: CheckerAdapter): boolean {
  if (!ts.isIdentifier(key)) return false;
  const initializer = constInitializer(key, checker);
  if (!initializer) return configuredLocaleFormatter(key, checker);
  return (
    ts.isTemplateExpression(initializer) &&
    initializer.templateSpans.every((span) => selectedPart(span.expression, checker))
  );
}
