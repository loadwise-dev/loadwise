import { IsString } from 'class-validator';
import { Entry } from './entry';

// Parses a JSON-encoded form field.
function parseJsonArray(value: unknown): unknown {
  if (typeof value !== 'string') return value;
  return JSON.parse(value);
}

export class Dto {
  entries = parseJsonArray(Entry.raw);
  check = IsString;
}
