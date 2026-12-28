function build(name: string, size: number, color: string, label?: string) {
  return name + size + color + (label ?? "");
}
export const a = build("a", 1, "red");
export const b = build("b", 2, "blue", "x");

function literal(kind: "a" | "b", count: 1 | 2, flag: boolean, extra: string[]) {
  return [kind, count, flag, extra];
}
export const c = literal("a", 1, true, []);

const arrow = (first: number, second: number, third: number, fourth = 4) => first + second + third + fourth;
export const d = arrow(1, 2, 3);

function spread(a: number, b: number, c: number, d: number) {
  return a + b + c + d;
}
const values = [1, 2, 3, 4] as const;
export const e = spread(...values);

function sameType(a: string, b: string, c: string, d: string) {
  return a + b + c + d;
}
export const f = sameType("1", "2", "3", "4");

/** Documented. */
function documented(a: number, b: string, c: boolean, d: bigint) {
  return [a, b, c, d];
}
export const g = documented(1, "2", true, 3n);

export function exported(a: number, b: string, c: boolean, d: bigint) {
  return [a, b, c, d];
}

function shared(a: number, b: string, c: boolean, d: bigint) {
  return [a, b, c, d];
}
export const h = shared(1, "2", true, 3n);

class Widget {
  private paint(x: number, y: string, z: boolean, w: bigint) {
    return [x, y, z, w];
  }
  draw() {
    return this.paint(1, "y", false, 2n);
  }
}
export const widget = new Widget();

function generic<T>(item: T, count: number, label: string, enabled: boolean) {
  return [item, count, label, enabled];
}
export const i = generic(1, 2, "3", true);

function longCall(alphaParameterName: number, betaParameterName: string, gammaParameterName: boolean, deltaParameterName: bigint) {
  return [alphaParameterName, betaParameterName, gammaParameterName, deltaParameterName];
}
export const j = longCall(1111111111, "2222222222222222222222", true, 33333333333333333333333333333333333n);
