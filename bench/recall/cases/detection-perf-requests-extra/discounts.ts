interface Discount {
  id: number;
  percentage: number;
}

export function eligible(ids: number[], allowed: number[]) {
  const accepted: number[] = [];
  for (const id of ids) {
    if (new Set(allowed).has(id)) accepted.push(id); // expect: rebuild-lookup-in-loop
  }
  return accepted;
}

export function eligibleWithIndex(ids: number[], allowed: number[]) {
  const index = new Set(allowed);
  const accepted: number[] = [];
  for (const id of ids) {
    if (index.has(id)) accepted.push(id); // clean: rebuild-lookup-in-loop
  }
  return accepted;
}

export function percentages(ids: number[], entries: [number, number][]) {
  const results: number[] = [];
  for (const id of ids) {
    results.push(new Map(entries).get(id) ?? 0); // expect: rebuild-lookup-in-loop
  }
  return results;
}

export function discountsById(discounts: Discount[]) {
  return discounts.reduce<Record<number, Discount>>(
    (index, discount) => ({ ...index, [discount.id]: discount }), // expect: reduce-copy-accumulator
    {},
  );
}

export function discountsWithMutableIndex(discounts: Discount[]) {
  return discounts.reduce<Record<number, Discount>>((index, discount) => {
    index[discount.id] = discount; // clean: reduce-copy-accumulator
    return index;
  }, {});
}

export function discountIds(discounts: Discount[]) {
  return discounts.reduce<number[]>((ids, discount) => [...ids, discount.id], []); // expect: reduce-copy-accumulator
}
