import { format } from 'node:util';

export class TeamService {
  run(value: string): string {
    return this.describe(format(value));
  }

  private describe(value: string): string {
    const text = format('%s', value);
    return text.trim();
  }
}
