import { readFileSync } from 'node:fs';
export const resetPin = () => Math.floor(Math.random() * 10000);
