import type { Request } from './http';
// Provided at runtime by the host.
declare global { const detectLanguage: (request: Request) => string; }
export class Defaults {
  private detectLanguage(request: Request): string {
    const selected = detectLanguage(request);
    return selected;
  }
  greet(request: Request) { return this.detectLanguage(request); }
}