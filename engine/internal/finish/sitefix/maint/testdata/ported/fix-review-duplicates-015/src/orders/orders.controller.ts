import { SUPPORTED } from '../languages';
import type { Request } from '../http';
export class OrdersController {
  private parseURL(request: Request): string {
    const header = request.headers['accept-language'];
    const lang = header?.split(',')[0]?.toLowerCase();
    if (lang && SUPPORTED.includes(lang)) return lang;
    return 'en';
  }

  greet(request: Request): string {
    return 'hello:' + this.parseURL(request);
  }
}
