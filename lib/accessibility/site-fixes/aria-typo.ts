import { ts } from '../../shared/analysis/compiler.js';
import type { FixResult, SiteFixBuilder } from '../../shared/types.js';
import type { SourceFile, StringLiteral } from 'typescript';
import { closestAttributeName, closestRoleName, validAttributeNames, validRoleNames } from '../aria-tables.js';
import { intrinsicTagPattern } from '../markup.js';

const ordinaryAriaName = /^aria-[a-z]+$/;
const ordinaryRoleName = /^[a-z][a-z-]*$/i;
const maxRoleFixDistance = 1;

function roleTypo(initializer: StringLiteral, sourceFile: SourceFile): FixResult | undefined {
  const quotedRole = initializer.getText(sourceFile);
  const role = quotedRole.slice(1, -1);
  const normalizedRole = role.toLowerCase();
  if (
    quotedRole[0] !== quotedRole.at(-1) ||
    role !== initializer.text ||
    !ordinaryRoleName.test(role) ||
    validRoleNames.has(normalizedRole)
  )
    return;
  const replacement = closestRoleName(normalizedRole, maxRoleFixDistance);
  if (!replacement) return;

  return {
    edits: [{ start: initializer.getStart(sourceFile) + 1, end: initializer.end - 1, text: replacement }],
    note: `Verify that the ${replacement} role matches the element's behavior, keyboard support and accessible name.`,
    requiresReview: true,
  };
}

const ariaTypo: SiteFixBuilder = ({ finding, node, sourceFile }) => {
  if (!sourceFile || !node || !ts.isIdentifier(node) || !ts.isJsxAttribute(node.parent) || node.parent.name !== node)
    return;
  const start = node.getStart(sourceFile);
  const location = sourceFile.getLineAndCharacterOfPosition(start);
  if (location.line + 1 !== finding.line || location.character + 1 !== finding.column) return;

  const attribute = node.parent;
  const opening = attribute.parent.parent;
  if (!intrinsicTagPattern.test(opening.tagName.getText(sourceFile))) return;

  const names = new Set<string>();
  for (const sibling of opening.attributes.properties) {
    if (!ts.isJsxAttribute(sibling)) return;
    const name = sibling.name.getText(sourceFile).toLowerCase();
    if (names.has(name)) return;
    names.add(name);
  }

  const typo = node.getText(sourceFile);
  if (typo === 'role') {
    if (!attribute.initializer || !ts.isStringLiteral(attribute.initializer)) return;
    return roleTypo(attribute.initializer, sourceFile);
  }
  if (!ordinaryAriaName.test(typo) || validAttributeNames.has(typo)) return;
  const replacement = closestAttributeName(typo);
  if (!replacement) return;
  for (const name of names) {
    if (name !== typo && name.startsWith('aria-') && closestAttributeName(name) === replacement) return;
  }

  return {
    edits: [{ start, end: node.end, text: replacement }],
    note: `Verify that ${replacement} is the intended ARIA attribute for the existing value.`,
    requiresReview: true,
  };
};

export default { 'a11y-invalid-aria': ariaTypo };
