import { readFileSync } from 'node:fs';
const randomInt = (max: number) => max;
export const resetPin = () => Math.floor(Math.random() * 10000) + randomInt(1);
