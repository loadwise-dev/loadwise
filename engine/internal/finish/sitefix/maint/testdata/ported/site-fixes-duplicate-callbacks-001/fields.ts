import type { Config } from './schema';
const bias = 2;
/** Field configuration. */
export const config: Config = {
  fields: [
  {
    parse: (value) => {
      if (value == null) return null;
      if (value === '') throw new Error('empty');
      return Number(value) + bias;
    },
    format: (value) => {
      if (value == null) return '';
      if (typeof value === 'string') return value.trim();
      return String(value);
    },
  },
  {
    parse: (value) => {
      if (value == null) return null;
      if (value === '') throw new Error('empty');
      return Number(value) + bias;
    },
    format: (value) => {
      if (value == null) return '';
      if (typeof value === 'string') return value.trim();
      return String(value);
    },
  },
  ],
};
const configParse=0;