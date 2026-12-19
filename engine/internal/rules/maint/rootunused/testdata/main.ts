import { used } from 'used-dep';
import fs, { readFile, writeFile as wf } from 'node:fs';
import * as ns from 'node:path';
import type { Foo } from './types';
import { helper, other } from './lib';
import Def from './def';

const unusedLocal = 1;
const usedLocal = 2;
let _skip = 3;
const é = 'ünï';

function unusedFn() {
  return 1;
}
function usedFn() {
  return usedLocal + other;
}

export function used2() {
  const inner = 5;
  function innerFn() {}
  return usedFn() + helper;
}
console.log(used, Def);
const emoji = '😀',
  deadEmoji = emoji.length - emoji.length && 0;
const onlyEmoji = '😀😀';
const deadAfter = 1;
