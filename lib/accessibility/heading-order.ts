import type { Finding } from '../shared/types.js';
import { validRoleNames } from './aria-tables.js';
import { attributeNamed, isOpaqueWrapper } from './markup.js';
import type { MarkupDocument, MarkupElement } from './markup.js';
import { finding, isCertainlyHidden, isPossiblyHidden } from './rule-utilities.js';

const headingTag = /^h([1-6])$/;
const headingAriaLevel = /^[1-6]$/;
const defaultHeadingLevel = 2;

type HeadingLevel = number | 'unknown' | undefined;

// An element with `role="heading"` is a heading at its `aria-level`. A computed role or level could make a heading of
// any level, and a native heading with another role is not a heading at all.
function headingLevel(element: MarkupElement): HeadingLevel {
  const role = attributeNamed(element, 'role');
  if (role?.value.kind === 'dynamic') return 'unknown';
  const nativeLevel = Number(headingTag.exec(element.tagName)?.[1]) || undefined;
  const activeRole = role?.value.text
    .toLowerCase()
    .split(/\s+/)
    .find((token) => validRoleNames.has(token));
  if (!activeRole) return nativeLevel;
  if (activeRole !== 'heading') return undefined;
  const level = attributeNamed(element, 'aria-level');
  if (!level) return nativeLevel ?? defaultHeadingLevel;
  if (level.value.kind === 'dynamic') return 'unknown';
  const levelText = level.value.text.trim();
  return headingAriaLevel.test(levelText) ? Number(levelText) : 'unknown';
}

function describeHeading(element: MarkupElement): string {
  return headingTag.test(element.tagName) ? `<${element.tagName}>` : `<${element.tagName} role="heading">`;
}

function skippedLevelFinding(
  document: MarkupDocument,
  element: MarkupElement,
  previousLevel: number,
  conditional: boolean,
): Finding {
  return finding(
    document,
    element,
    'a11y-heading-level-skipped',
    conditional
      ? `The outline from the level ${previousLevel} heading to ${describeHeading(element)} skips a level regardless of which conditional headings render.`
      : `${describeHeading(element)} follows a level ${previousLevel} heading and skips a level, so the outline screen reader users navigate by has a gap. Use level ${previousLevel + 1} and style it as needed.`,
  );
}

interface HeadingWalk {
  document: MarkupDocument;
  findings: Finding[];
  previousLevel: number | undefined;
  highestReachableLevel?: number;
}

// Only report a gap that no combination of optional headings can bridge.
// Each optional heading can extend the reachable outline by at most one level, in source order.
function trackHeading(
  walk: HeadingWalk,
  element: MarkupElement,
  level: number | 'unknown',
  isUncertain: boolean,
): void {
  if (level === 'unknown') {
    walk.previousLevel = undefined;
    return;
  }
  if (isUncertain) {
    if (walk.previousLevel !== undefined) {
      const reachable = walk.highestReachableLevel ?? walk.previousLevel;
      walk.highestReachableLevel = level === reachable + 1 ? level : reachable;
    }
    return;
  }
  if (walk.previousLevel !== undefined && level > (walk.highestReachableLevel ?? walk.previousLevel) + 1) {
    walk.findings.push(
      skippedLevelFinding(walk.document, element, walk.previousLevel, walk.highestReachableLevel !== undefined),
    );
  }
  walk.previousLevel = level;
  walk.highestReachableLevel = undefined;
}

// A certainly hidden element and everything in it are outside the outline, so they are skipped altogether.
function walkHeadings(walk: HeadingWalk, element: MarkupElement, isUncertain: boolean): void {
  if (['template', 'noscript', 'iframe'].includes(element.tagName)) return;
  // Components decide whether to render their children. A spread can change an element's role or hide its subtree.
  if (isOpaqueWrapper(element) || element.hasSpreadAttributes) {
    walk.previousLevel = undefined;
    return;
  }
  if (isCertainlyHidden(element)) return;
  const isUncertainHere = isUncertain || element.isConditional === true || isPossiblyHidden(element);
  const level = headingLevel(element);
  if (level !== undefined) trackHeading(walk, element, level, isUncertainHere);
  for (const child of element.children) walkHeadings(walk, child, isUncertainHere);
}

// Each root is its own page or component; headings in different roots are not ordered against each other.
function skippedHeadingFindings(document: MarkupDocument, root: MarkupElement): Finding[] {
  const walk: HeadingWalk = { document, findings: [], previousLevel: undefined };
  walkHeadings(walk, root, false);
  return walk.findings;
}

export { skippedHeadingFindings };
