import { helper } from './helper';

function plain() {
  return 1;
}

function usesImport() {
  return helper();
}

// explains
function commented() {}

export const value = 2;
