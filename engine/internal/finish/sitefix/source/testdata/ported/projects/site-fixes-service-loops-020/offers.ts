import { Repository } from 'typeorm';
export class OfferService {
  constructor(private offers: Repository<{ id: string; status: string }>) {}
  async close(id: string): Promise<boolean> {
    const result = await this.offers.update({ id, status: 'open' }, { status: 'closed' });
    return !!result.affected;
  }
}
