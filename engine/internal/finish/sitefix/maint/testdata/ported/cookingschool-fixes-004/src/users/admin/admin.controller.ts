import { SUPPORTED } from '../../languages';
import type { Request } from '../../http';
const fallback = 'en';
export class Controller {
  prefix = 'hello';
  private detectLanguage(request: Request): string {
    const header = request.headers['accept-language'];
    const lang = header?.split(',')[0]?.toLowerCase();
    if (lang && SUPPORTED.includes(lang)) return lang;
    return fallback;
  }

  greet(request: Request): string {
    return 'hello:' + this.detectLanguage(request);
  }
}
