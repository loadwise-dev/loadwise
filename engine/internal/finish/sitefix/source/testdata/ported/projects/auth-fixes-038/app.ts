import { readFileSync } from 'node:fs'; // eslint-disable-line
export const resetPin = () => Math.floor(Math.random() * 10000);
