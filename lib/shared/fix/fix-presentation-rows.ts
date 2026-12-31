import type { RowRegion } from '../types/fix-presentation.js';

// Lines that differ between two texts: `[first, beforeEnd)` of `before` became `[first, afterEnd)`
// of `after`.
function changedRows(beforeRows: readonly string[], afterRows: readonly string[]): RowRegion {
  let first = 0;
  while (first < beforeRows.length && first < afterRows.length && beforeRows[first] === afterRows[first]) first++;
  let same = 0;
  while (
    same < beforeRows.length - first &&
    same < afterRows.length - first &&
    beforeRows[beforeRows.length - 1 - same] === afterRows[afterRows.length - 1 - same]
  )
    same++;
  return { first, beforeEnd: beforeRows.length - same, afterEnd: afterRows.length - same };
}

export { changedRows };
