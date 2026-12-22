// SPDX-License-Identifier: MIT

// The word eslint-disable here is part of the notice.

/* eslint-disable no-console */

// oxlint-disable-next-line no-console

// prettier-ignore

/** @format */

import { initialize } from './bootstrap';

// Handle an optional JSON field from a form.
function parseItems(value: unknown): unknown {
  if (value === undefined || value === null || value === '') return undefined;
  if (Array.isArray(value)) return value;
  if (typeof value === 'string') {
    try {
      const parsed: unknown = JSON.parse(value);
      return Array.isArray(parsed) ? parsed : [parsed];
    } catch {
      return value;
    }
  }
  return value;
}

initialize();
export const transform = (input: unknown) => parseItems(input);
