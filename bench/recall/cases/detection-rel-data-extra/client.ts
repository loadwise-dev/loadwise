'use client';

export function accountTitle(): string {
  return process.env.ACCOUNT_TITLE ?? 'Account'; // expect: next-server-env-in-client
}

export function publicAccountTitle(): string {
  return process.env.NEXT_PUBLIC_ACCOUNT_TITLE ?? 'Account'; // clean: next-server-env-in-client
}
