import { helper } from './helper.js';

export const x = helper('é');
export const second = helper('b');
export const third = helper('c');
export const fourth = helper('d');
export const fifth = helper('e');

interface Rich {
  title: string;
  count: number;
  flag: boolean;
  missing: undefined;
  other: unknown;
  when: Date;
  tags: string[];
  list: Array<string>;
  frozen: ReadonlyArray<number>;
  mode: 'on' | 'off' | null;
  nested: { inner: string; deeper: { leaf: boolean } };
  grid: string[][];
  maybe: string | undefined;
  a1: string;
  a2: string;
  a3: string;
  a4: string;
  a5: string;
  a6: string;
  a7: string;
}
export const y: Rich | undefined = undefined;
