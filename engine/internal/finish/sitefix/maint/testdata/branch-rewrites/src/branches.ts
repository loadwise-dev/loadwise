declare function log(value: unknown): void;
declare const config: { retries?: number; name?: string };

export function sameExits(a: number, b: string, c: boolean): number {
  if (a > 1) return 0;
  if (b === 'x') return 0;
  if (c) return 0;
  if (a > 2) return 1;
  if (b === 'y') return 1;
  if (a === 10) log(0);
  if (a === 11) log(1);
  if (a === 12) log(2);
  if (a === 13) log(3);
  if (a === 14) log(4);
  if (a === 15) log(5);
  if (a === 16) log(6);
  if (a === 17) log(7);
  if (a === 18) log(8);
  if (a === 19) log(9);
  if (a === 20) log(10);
  return a;
}

export function assigns(state: { value?: string; count?: number }, input: string): string {
  const local = state;
  if (!local.value) local.value = input;
  if (!state.count) {
    state.count = 1;
  }
  if (input === 'k0') log(0);
  if (input === 'k1') log(1);
  if (input === 'k2') log(2);
  if (input === 'k3') log(3);
  if (input === 'k4') log(4);
  if (input === 'k5') log(5);
  if (input === 'k6') log(6);
  if (input === 'k7') log(7);
  if (input === 'k8') log(8);
  if (input === 'k9') log(9);
  if (input === 'k10') log(10);
  if (input === 'k11') log(11);
  if (input === 'k12') log(12);
  return local.value;
}

export function literals(text: string): string {
  const ch = text[0];
  let value = '';
  if (ch === 'a') {
    value += 'a';
  } else if (ch === 'b') {
    value += 'b';
  } else if (ch === 'c') {
    log(ch);
  } else {
    value += ch;
  }
  if (text.length === 0) log(0);
  if (text.length === 1) log(1);
  if (text.length === 2) log(2);
  if (text.length === 3) log(3);
  if (text.length === 4) log(4);
  if (text.length === 5) log(5);
  if (text.length === 6) log(6);
  if (text.length === 7) log(7);
  if (text.length === 8) log(8);
  if (text.length === 9) log(9);
  if (text.length === 10) log(10);
  if (text.length === 11) log(11);
  if (text.length === 12) log(12);
  return value;
}

export function conditionals(flag: number, name: string): string {
  const ready = flag > 1 ? true : false;
  const label = flag > 2 ? 'ready' : (name === 'x' ? 'ready' : 'pending');
  const negated = name ? false : true;
  if (flag === 0) log(0);
  if (flag === 1) log(1);
  if (flag === 2) log(2);
  if (flag === 3) log(3);
  if (flag === 4) log(4);
  if (flag === 5) log(5);
  if (flag === 6) log(6);
  if (flag === 7) log(7);
  if (flag === 8) log(8);
  if (flag === 9) log(9);
  if (flag === 10) log(10);
  if (flag === 11) log(11);
  if (flag === 12) log(12);
  return label + ready + negated;
}

export function guards(value: string | undefined, limit: number): boolean {
  if (!value) {
    return false;
  }
  if (value.length > limit) {
    return true;
  }
  if (limit > 3) return value.startsWith('x');
  return false;
  log(0); if (limit === 0) log(0);
  log(1); if (limit === 1) log(1);
  log(2); if (limit === 2) log(2);
  log(3); if (limit === 3) log(3);
  log(4); if (limit === 4) log(4);
  log(5); if (limit === 5) log(5);
  log(6); if (limit === 6) log(6);
  log(7); if (limit === 7) log(7);
  log(8); if (limit === 8) log(8);
  log(9); if (limit === 9) log(9);
  log(10); if (limit === 10) log(10);
  log(11); if (limit === 11) log(11);
}

export function decode(rawA: unknown, rawB: unknown, rawC: unknown, mode: number) {
  const a: unknown = rawA;
  const b: unknown = rawB;
  const c: unknown = rawC;
  const parsedA: unknown = typeof a === 'string' ? JSON.parse(a) : a;
  const parsedB: unknown = typeof b === "string" ? JSON.parse(b) : b;
  const parsedC: unknown = typeof c === 'string' ? JSON.parse(c) : c;
  if (mode === 0) log(0);
  if (mode === 1) log(1);
  if (mode === 2) log(2);
  if (mode === 3) log(3);
  if (mode === 4) log(4);
  if (mode === 5) log(5);
  if (mode === 6) log(6);
  if (mode === 7) log(7);
  if (mode === 8) log(8);
  if (mode === 9) log(9);
  if (mode === 10) log(10);
  if (mode === 11) log(11);
  return [parsedA, parsedB, parsedC];
}
