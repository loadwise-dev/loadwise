import { staticAttributeText, walkElements } from './markup.js';
import type { MarkupElement } from './markup.js';
import { finding, hasAttribute, isPossiblyHidden } from './rule-utilities.js';
import type { ElementRule } from './rules.js';

const tableSections: ReadonlySet<string> = new Set(['thead', 'tbody', 'tfoot']);
const nativeControls: ReadonlySet<string> = new Set(['button', 'input', 'select', 'textarea']);
const namedWhitespace =
  /&(?:nbsp;?|(?:NewLine|Tab|NonBreakingSpace|ensp|emsp|emsp13|emsp14|numsp|puncsp|thinsp|ThinSpace|hairsp|VeryThinSpace|MediumSpace|ThickSpace);)/g;
const numericReference = /&#(?:[xX]([0-9a-fA-F]+)|([0-9]+));?/g;
const minimumDataTableRows = 2;
const minimumDataTableColumns = 2;

function uncertainTableMarkup(element: MarkupElement): boolean {
  return (
    !element.isIntrinsic ||
    element.hasSpreadAttributes ||
    element.isConditional === true ||
    hasAttribute(element, 'style') ||
    ['iframe', 'slot', 'template'].includes(element.tagName)
  );
}

function hasNonblankName(text: string | undefined): boolean {
  if (!text) return false;
  // The markup reader preserves source text. Only references that decode to whitespace affect this check.
  const normalized = text.replaceAll(namedWhitespace, ' ').replaceAll(numericReference, (reference, hex, decimal) => {
    const codePoint = Number.parseInt(hex ?? decimal, hex === undefined ? 10 : 16);
    return codePoint <= 0x10ffff && !String.fromCodePoint(codePoint).trim() ? ' ' : reference;
  });
  return Boolean(normalized.trim());
}

function cellHasControl(cell: MarkupElement): boolean {
  for (const element of walkElements(cell.children)) {
    if (nativeControls.has(element.tagName)) return true;
  }
  return false;
}

const dataTableMissingHeaders: ElementRule = (table, { document, ancestors, includesOtherTemplates, isStaticHtml }) => {
  if (table.tagName !== 'table' || !isStaticHtml || includesOtherTemplates) return [];
  if (
    ['role', 'aria-labelledby', 'aria-describedby'].some((name) => hasAttribute(table, name)) ||
    ancestors.some(
      (ancestor) => ancestor.tagName === 'table' || uncertainTableMarkup(ancestor) || isPossiblyHidden(ancestor),
    )
  )
    return [];
  for (const element of walkElements([table])) {
    if (
      uncertainTableMarkup(element) ||
      isPossiblyHidden(element) ||
      (element !== table && element.tagName === 'table')
    )
      return [];
  }

  const captions = table.children.filter((child) => child.tagName === 'caption');
  if (
    captions.length > 1 ||
    (!hasNonblankName(staticAttributeText(table, 'aria-label')) && !hasNonblankName(captions[0]?.staticText))
  )
    return [];
  const rows = table.children.flatMap((child) => {
    if (child.tagName === 'caption' || child.tagName === 'colgroup') return [];
    return tableSections.has(child.tagName) ? child.children : [child];
  });
  const width = rows[0]?.children.length ?? 0;
  if (rows.length < minimumDataTableRows || width < minimumDataTableColumns) return [];
  for (const row of rows) {
    if (row.tagName !== 'tr' || row.children.length !== width) return [];
    if (
      row.children.some(
        (cell) =>
          cell.tagName !== 'td' || ['headers', 'colspan', 'rowspan', 'role'].some((name) => hasAttribute(cell, name)),
      )
    )
      return [];
  }
  // An interactive control in every cell may be a keypad or form layout.
  if (rows.every((row) => row.children.every(cellHasControl))) return [];
  return [
    finding(
      document,
      table,
      'a11y-data-table-missing-headers',
      'This named data table has no header cells. Review which cells describe rows or columns and associate them with the data.',
    ),
  ];
};

export { dataTableMissingHeaders };
