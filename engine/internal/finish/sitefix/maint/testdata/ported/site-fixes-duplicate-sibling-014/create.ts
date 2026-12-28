// SPDX-License-Identifier: MIT

/* eslint-disable no-console
 * Permission to redistribute is hereby granted.
 */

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
