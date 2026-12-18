// A Vue template ref, `const el = ref<HTMLElement | null>(null)`, holds a DOM element. Without `vue` installed `ref`
// returns `any`, so `el.value.innerHTML` resolves to no DOM declaration; the explicit type argument still names the
// element type, and it resolves from the compiler's DOM library.
import { ts, isDefaultLibrary } from '../../shared/analysis/compiler.js';
import { importedFrom, stripExpression } from '../bindings.js';
import type { Expression, TypeNode } from 'typescript';
import type { CheckerAdapter } from '../../shared/types.js';

const VUE_MODULES = new Set(['vue', '@vue/reactivity', '@vue/runtime-core', '@vue/runtime-dom']);
const REF_FACTORIES = new Set(['ref', 'shallowRef']);
const DOM_ELEMENT_TYPE = /^(?:Element|HTML\w*Element|SVG\w*Element)$/;

function isDomElementTypeName(typeNode: TypeNode, checker: CheckerAdapter): boolean {
  if (!ts.isTypeReferenceNode(typeNode) || !ts.isIdentifier(typeNode.typeName)) return false;
  if (!DOM_ELEMENT_TYPE.test(typeNode.typeName.text)) return false;
  const declarations = checker.getSymbolAtLocation(typeNode.typeName)?.declarations ?? [];
  return (
    declarations.length > 0 &&
    declarations.every((declaration) => isDefaultLibrary(checker, declaration.getSourceFile()))
  );
}

function isNullish(typeNode: TypeNode): boolean {
  if (typeNode.kind === ts.SyntaxKind.UndefinedKeyword) return true;
  return ts.isLiteralTypeNode(typeNode) && typeNode.literal.kind === ts.SyntaxKind.NullKeyword;
}

// `HTMLElement`, `HTMLDivElement | null`: every non-nullish member must be a DOM element type.
function namesOnlyDomElements(typeNode: TypeNode, checker: CheckerAdapter): boolean {
  const members = ts.isUnionTypeNode(typeNode) ? [...typeNode.types] : [typeNode];
  const elements = members.filter((member) => !isNullish(member));
  return elements.length > 0 && elements.every((member) => isDomElementTypeName(member, checker));
}

function isVueElementRefInitializer(initializer: Expression | undefined, checker: CheckerAdapter): boolean {
  const call = initializer && stripExpression(initializer);
  if (!call || !ts.isCallExpression(call) || call.typeArguments?.length !== 1) return false;
  const binding = importedFrom(call.expression, checker);
  if (!binding || !VUE_MODULES.has(binding.module) || !REF_FACTORIES.has(binding.exported ?? '')) return false;
  return namesOnlyDomElements(call.typeArguments[0], checker);
}

// `el.value` (or `el.value!`) where `el` is a const Vue ref typed with a DOM element and its own type is unresolved.
function isUnresolvedVueElementRef(receiver: Expression, checker: CheckerAdapter): boolean {
  const access = stripExpression(receiver);
  if (!ts.isPropertyAccessExpression(access) || access.name.text !== 'value') return false;
  if (!ts.isIdentifier(access.expression)) return false;
  if (!(checker.getTypeAtLocation(access).flags & ts.TypeFlags.Any)) return false;
  const declaration = checker.getSymbolAtLocation(access.expression)?.declarations?.[0];
  if (!declaration || !ts.isVariableDeclaration(declaration)) return false;
  const isConst = (ts.getCombinedNodeFlags(declaration) & ts.NodeFlags.Const) !== 0;
  return isConst && isVueElementRefInitializer(declaration.initializer, checker);
}

export { isUnresolvedVueElementRef };
