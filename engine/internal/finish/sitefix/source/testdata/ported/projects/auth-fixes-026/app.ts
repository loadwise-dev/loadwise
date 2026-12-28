import { randomInt as cryptoRandomInt } from 'node:crypto';
export const resetPin = (cryptoRandomInt: (max: number) => number) => Math.floor(Math.random() * 10000);