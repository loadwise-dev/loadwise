export function hasActive(users: { active: boolean }[]): boolean {
  return users.filter((u) => u.active).length > 0;
}

export function hasNoActive(users: { active: boolean }[]): boolean {
  return users.filter((u) => u.active).length === 0;
}

export function minScore(scores: number[]): number {
  return [...scores].sort((a, b) => a - b)[0];
}

export function maxScore(scores: number[]): number {
  return scores.toSorted((a, b) => a - b).at(-1)!;
}

export function flattenNames(items: string[]): string[] {
  return items.reduce<string[]>((acc, item) => [...acc, item], []);
}

export function indexFlags(items: string[]): Record<string, boolean> {
  return items.reduce((acc: Record<string, boolean>, item) => ({ ...acc, [item]: true }), {});
}

export function copyInLoop(items: string[]): string[] {
  let result: string[] = [];
  for (const item of items) {
    result = [...result, item];
  }
  return result;
}

export function copyObjectInLoop(items: string[]): Record<string, boolean> {
  let result: Record<string, boolean> = {};
  for (const item of items) {
    result = { ...result, [item]: true };
  }
  return result;
}

export function checkAllowed(items: string[], allowed: string[]): string[] {
  return items.filter((item) => new Set(allowed).has(item));
}
