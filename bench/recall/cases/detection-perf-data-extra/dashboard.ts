// Independent requests should reach the combinator before either has settled.
declare function loadOrders(): Promise<number>;
declare function loadReturns(): Promise<number>;

export async function slowTotals() {
  return Promise.all([await loadOrders(), await loadReturns()]); // expect: promise-combinator-serial-await
}

export function concurrentTotals() {
  return Promise.all([loadOrders(), loadReturns()]); // clean: promise-combinator-serial-await
}

export async function slowOutcomes() {
  return Promise.allSettled([await loadOrders(), await loadReturns()]); // expect: promise-combinator-serial-await
}

export function independentOutcomes() {
  return Promise.allSettled([loadOrders(), loadReturns()]); // clean: promise-combinator-serial-await
}
