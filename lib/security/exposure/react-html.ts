import { ts } from '../../shared/analysis/compiler.js';
import type { JsxAttribute } from 'typescript';
import type { CheckerAdapter } from '../../shared/types.js';

// `<script type="application/ld+json" dangerouslySetInnerHTML=... />` carries data, but
// `JSON.stringify` leaves `</script>` intact, so data in it can still close the element.
const jsonScriptAdvice =
  'Escape `<` in the serialized JSON, for example with `.replace(/</g, "\\\\u003c")`, so the data cannot close the script element.';

function isJsonScript(attribute: JsxAttribute) {
  const element = attribute.parent.parent;
  if (!ts.isIdentifier(element.tagName) || element.tagName.text !== 'script') return false;
  return element.attributes.properties.some(
    (property) =>
      ts.isJsxAttribute(property) &&
      ts.isIdentifier(property.name) &&
      property.name.text === 'type' &&
      !!property.initializer &&
      ts.isStringLiteral(property.initializer) &&
      property.initializer.text.includes('json'),
  );
}

// Only generate the DOMPurify edit when this exact runtime import is visible at the sink.
function hasDomPurifyAt(attribute: JsxAttribute, checker: CheckerAdapter) {
  const binding = checker.resolveName('DOMPurify', attribute, ts.SymbolFlags.Value, true);
  const declaration = binding?.declarations?.[0];
  if (
    !declaration ||
    !ts.isImportClause(declaration) ||
    declaration.isTypeOnly ||
    declaration.name?.text !== 'DOMPurify'
  )
    return false;
  const specifier = declaration.parent.moduleSpecifier;
  return ts.isStringLiteral(specifier) && specifier.text === 'dompurify';
}

export { hasDomPurifyAt, isJsonScript, jsonScriptAdvice };
