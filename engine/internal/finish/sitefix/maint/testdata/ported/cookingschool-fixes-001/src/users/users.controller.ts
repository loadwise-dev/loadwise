import { SUPPORTED } from '../languages';
import type { Request } from '../http';
const fallback = 'en';
export class UsersController {
  prefix = 'hello';
  private detectLanguage(request: Request): string {
    const header = request.headers['accept-language'];
    const lang = header?.split(',')[0]?.toLowerCase();
    if (lang && SUPPORTED.includes(lang)) return lang;
    // Arabic speakers fall back to English.
    return 'en';
  }

  greet(request: Request): string {
    return 'hello:' + this.detectLanguage(request);
  }
}
