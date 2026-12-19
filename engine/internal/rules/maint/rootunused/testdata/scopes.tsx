import React, { Fragment, useState } from 'react';
import { A, B, C, D, E, F, G, H, I, J, K, L } from './types';
import type { M, N } from './types';
import def, * as everything from './types';
import { Q as renamed, R } from './types';
import { Tpl, Cond } from './types';

export function one(A: number) {
  return A;
}
export function two() {
  var B = 1;
  return B;
}
export function three(x = C) {
  var C = 2;
  return x + C;
}
export function four() {
  try {
    return 1;
  } catch (D) {
    return D;
  }
}
export function five() {
  for (const E of []) {
    E;
  }
  for (let i = 0; i < 1; i++) {
    F;
  }
}
export function six() {
  {
    const G = 1;
    return G;
  }
}
export function seven<H>(value: H): H {
  return value;
}
export type Mapped = { [I in 'a' | 'b']: I };
export type Infers<T> = T extends Array<infer J> ? J : never;
export type UsesK = K;
export class Klass {
  L = 1;
  static {
    var M = 3;
    M;
  }
  m(): N {
    return null as any;
  }
}
export { renamed };
export { R as RR };
const fnExpr = function Q2() {
  return Q2;
};
const tag = (
  <div>
    <span />
  </div>
);
function Unused2<T>() {}
export const typeofUse: typeof everything = null as any;
label: for (;;) {
  break label;
}
switch (1) {
  case 1: {
    const Tpl = 1;
    Tpl;
  }
}
const obj = { Cond: 1 };
obj.Cond;
