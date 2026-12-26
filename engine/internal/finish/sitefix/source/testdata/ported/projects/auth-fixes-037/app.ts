import { randomInt } from 'crypto';
export const resetPin = (randomInt: (max: number) => number) => Math.floor(Math.random() * 10000);