/* Copyright Acme Corp. */

import { b } from './dep';

function wrap(value: string): string {
  const wrapped = '[' + value + ']';
  return wrapped;
}

export const y = wrap(b);
