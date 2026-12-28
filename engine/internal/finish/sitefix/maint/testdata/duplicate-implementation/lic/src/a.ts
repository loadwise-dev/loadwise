/* Copyright Acme Corp. */

import { a } from './dep';

function wrap(value: string): string {
  const wrapped = '[' + value + ']';
  return wrapped;
}

export const x = wrap(a);
