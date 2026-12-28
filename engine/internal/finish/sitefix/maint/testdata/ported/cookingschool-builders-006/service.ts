export function render() {
  const draw = (a: string, b: number, c: boolean, d: Date, e: RegExp, f: bigint) => [a, b, c, d, e, f];
  return draw('x', 1, true, new Date(), /y/, 1n);
}