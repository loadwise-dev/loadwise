// An AdonisJS controller: `request.input()` is raw, `request.validateUsing()` is validated.
import type { HttpContext } from '@adonisjs/core/http';

const items: string[] = [];
const limitValidator = { validate: (value: unknown) => value };

export default class ItemsController {
  async index({ request }: HttpContext) {
    return items.slice(0, Number(request.input('limit'))); // expect: request-number-unvalidated
  }

  async validated({ request }: HttpContext) {
    const { limit } = await request.validateUsing(limitValidator as any);
    return items.slice(0, Number(limit)); // clean: request-number-unvalidated
  }
}
