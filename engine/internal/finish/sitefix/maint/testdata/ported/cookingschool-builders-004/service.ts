export class CalendarService {
  async list(startDate: string, endDate: string, eventType?: string, chefId?: number) {
    return this.collect(startDate, endDate, eventType, 1, chefId, true);
  }
  async dashboard(start: string, end: string, chefId: number) {
    return this.collect(start, end, undefined, undefined, chefId);
  }
  private async collect(
    startDate: string,
    endDate: string,
    eventType?: string,
    locationId?: number | number[],
    chefId?: number,
    includeDetails = false,
  ) {
    return [startDate, endDate, eventType, locationId, chefId, includeDetails];
  }
}