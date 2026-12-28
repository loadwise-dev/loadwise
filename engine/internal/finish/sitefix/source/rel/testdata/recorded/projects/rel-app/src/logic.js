export function checkFlag(flag) {
  if (flag = true) {
    return 1;
  }
  return 0;
}

export function isInvalidNumber(x) {
  if (x === NaN) {
    return true;
  }
  return x !== Number.NaN;
}

export function isStr(x) {
  return typeof x === 'strng';
}

export function sumAll(items) {
  let total = 0;
  for (let i = 0; i <= items.length; i++) {
    total += items[i];
  }
  return total;
}

export function splitLines(content) {
  const lines = content.split('\n');
  return lines.length;
}
