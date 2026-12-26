import type { Config } from './schema';

/** Column mapping. */
export const config: Config = {
  columns: [
    {
      key: 'opensAt',
      parse: (value) => {
        if (value == null) return null;
        return new Date(String(value));
      },
      format: (value) => {
        if (value instanceof Date) return value.toISOString().split('T')[0];
        return String(value);
      },
    },
    {
      key: 'closedOn',
      parse: (value) => {
        if (value == null) return null;
        return new Date(String(value));
      },
      format: (value) => {
        if (value instanceof Date) return value.toISOString().split('T')[0];
        return String(value);
      },
    },
  ],
};
