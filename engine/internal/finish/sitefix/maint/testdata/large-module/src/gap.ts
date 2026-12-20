import { helper } from './helper.js';
import os from 'node:os';

export const value = helper(os.EOL);
export const second = helper('b');
export const third = helper('c');
export const fourth = helper('d');
export const fifth = helper('e');

interface Gap {
  field0: string;
  field1: string;
  field2: string;
  field3: string;
  field4: string;
  field5: string;
  field6: string;
  field7: string;
  field8: string;
  field9: string;
  field10: string;
  field11: string;
  field12: string;
  field13: string;
  field14: string;
  field15: string;
  field16: string;
  field17: string;
  field18: string;
  field19: string;
  field20: string;
  field21: string;
}
export function use(gap: Gap): string {
  return gap.field0;
}
