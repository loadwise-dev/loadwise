// One identity per label. A line can hold several findings of one rule (two unused imports on line 1, two
// `e?.stack` reads in one response), each labelled separately; they share rule, file and line. The first label at
// a site keeps the plain site key and every later one gets `#2`, `#3`, ... in file order, so existing keys stay
// stable and scoring, sampling, agreement and admission all count each label exactly once.

export const occurrenceKey = (siteKey: string, occurrence: number): string =>
  occurrence > 1 ? `${siteKey}#${occurrence}` : siteKey;

/** The unique identity of every item, in input order. */
export function occurrenceKeys<Item>(items: readonly Item[], siteKeyOf: (item: Item) => string): string[] {
  const seen = new Map<string, number>();
  return items.map((item) => {
    const siteKey = siteKeyOf(item);
    const occurrence = (seen.get(siteKey) ?? 0) + 1;
    seen.set(siteKey, occurrence);
    return occurrenceKey(siteKey, occurrence);
  });
}

/** Items keyed by their unique identity. */
export function byOccurrenceKey<Item>(items: readonly Item[], siteKeyOf: (item: Item) => string): Map<string, Item> {
  const keys = occurrenceKeys(items, siteKeyOf);
  return new Map(items.map((item, index) => [keys[index], item]));
}
