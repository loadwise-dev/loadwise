import { randomInt as cryptoRandomInt } from 'node:crypto';
export const resetPin = () => Math.floor(Math.random() * 10000);