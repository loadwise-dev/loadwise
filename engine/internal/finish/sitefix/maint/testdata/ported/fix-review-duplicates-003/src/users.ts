import type { Request } from './http';

export class Users {
  private detectLanguage(request: Request): string {
    const selected = detectLanguage(request);
    return selected;
  }
  greet(request: Request) { return this.detectLanguage(request); }
}