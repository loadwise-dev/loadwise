import { format as sharedFormat } from './shared';
function format(value: string) {
  return value.trim().toLowerCase();
}

export const label = format(" EXAMPLE ");