const enabled = process.env.DB_SSL === 'true';
export const config = { ssl: enabled ? { rejectUnauthorized: (false as const) } : false };
export function options(value: string) {
  if (value === 'true') return { rejectUnauthorized: false };
  return { rejectUnauthorized: true };
}