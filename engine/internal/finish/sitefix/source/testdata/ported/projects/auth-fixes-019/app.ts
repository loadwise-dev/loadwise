import { randomInt } from 'node:crypto';
export const roll = () => randomInt(6);
export const resetPin = () => Math.floor(Math.random() * 10000);
