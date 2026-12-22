import { LookupService } from './lookup.js';
export class Report {
  constructor(private lookup: LookupService) {}
  async names(ids: IterableIterator<string>) {
    const names: string[] = [];
    for (const id of ids) {
      const grade = await this.lookup.findGrade(id);
      if (grade) names.push(grade.id);
    }
    return names;
  }
}
