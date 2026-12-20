export function scoreTyped(input: { a: number; b: number; c: string; items: number[] }, mode: string) {
  let result = 0;
  if (input.a > 1) result += 1;
  if (input.b > 1) result += 2;
  if (mode === 'x') result += 3;
  if (mode === 'y') result += 4;
  if (input.c === 'z') result += 5;
  for (const item of input.items) {
    if (item > 10) {
      result += item;
    } else if (item < 0) {
      result -= item;
    }
    if (item === 5) {
      result *= 2;
    }
  }
  if (input.a > 2) result += 6;
  if (input.b > 3) result += 7;
  if (mode === 'w') result += 8;
  if (input.c === 'q') result += 9;
  if (input.a > 5) result += 10;
  return result > 0 ? true : false;
}
