export function render() {
  const draw = (a: string, b: number, c: boolean, d: number, e: RegExp, f: bigint) => [a, b, c, d, e, f];
  return draw('x', 1, true, 2, /y/, 1n);
}