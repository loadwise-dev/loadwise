import { OfferService } from './offers.js';
export class Expirer {
  constructor(private offers: OfferService) {}
  async run(ids: string[]) {
    let closed = 0;
    for (const id of ids) {
      if (await this.offers.close(id)) closed++;
    }
    for (const id of ids) {
      await this.offers.close(id);
    }
    return closed;
  }
}
