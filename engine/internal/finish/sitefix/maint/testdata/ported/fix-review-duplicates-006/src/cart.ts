#!/usr/bin/env node
export function total(values: number[]) {
  let sum = 0;
  for (const value of values) sum += value;
  return sum;
}
