export function cloneConfig() {
  const input = { host: 'localhost', port: 5432, tags: ['a', 'b'] };
  return JSON.parse(JSON.stringify(input));
}

export function cloneLiteral() {
  return JSON.parse(JSON.stringify({ a: 1, b: 'two', c: true, d: [1, 2] }));
}

export function returnNewline(x: number) {
  return
  x + 1;
}

export function returnInFinally() {
  try {
    return 42;
  } finally {
    return;
  }
}
