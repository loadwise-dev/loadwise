import { hash as computeDigest } from 'bcryptjs';

export function bucket(value: string, hash: (input: string) => number) {
  return hash(value); // clean: password-hash-pure-js
}

export async function digest(value: string) {
  return computeDigest(value, 12); // expect: password-hash-pure-js
}
