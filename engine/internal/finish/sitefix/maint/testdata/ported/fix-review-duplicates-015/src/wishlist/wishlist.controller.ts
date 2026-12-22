import { SUPPORTED } from '../languages';
import type { Request } from '../http';
export class wishlist {
  private parseUrl(request: Request): string {
    const header = request.headers['accept-language'];
    const lang = header?.split(',')[0]?.toLowerCase();
    if (lang && SUPPORTED.includes(lang)) return lang;
    return 'ar';
  }

  greet(request: Request): string {
    return 'hello:' + this.parseUrl(request);
  }
}
