// Counts keyed items and reports which keys occur more often after a change than before it.

function countBy<Item>(items: readonly Item[], keyOf: (item: Item) => string): Map<string, number> {
  const counts = new Map<string, number>();
  for (const item of items) {
    const key = keyOf(item);
    counts.set(key, (counts.get(key) ?? 0) + 1);
  }
  return counts;
}

function newEntries(afterCounts: ReadonlyMap<string, number>, beforeCounts: ReadonlyMap<string, number>): string[] {
  const increased: string[] = [];
  for (const [key, count] of afterCounts) {
    if (count > (beforeCounts.get(key) ?? 0)) increased.push(key);
  }
  return increased;
}

export { countBy, newEntries };
