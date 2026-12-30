export function isMissingBalance(balance: number): boolean {
  return balance === Number.NaN; // expect: nan-comparison
}

export function isInvalidBalance(balance: number): boolean {
  return Number.isNaN(balance); // clean: nan-comparison
}

export function sortedBalances(balances: number[]): number[] {
  return balances.sort(); // expect: numeric-array-default-sort
}

export function ascendingBalances(balances: number[]): number[] {
  return balances.sort((left, right) => left - right); // clean: numeric-array-default-sort
}

export async function readBalance(load: () => Promise<number>): Promise<number | null> {
  try {
    return load(); // expect: promise-return-escapes-catch
  } catch {
    return null;
  }
}

export async function readBalanceOrNull(load: () => Promise<number>): Promise<number | null> {
  try {
    return await load(); // clean: promise-return-escapes-catch
  } catch {
    return null;
  }
}
