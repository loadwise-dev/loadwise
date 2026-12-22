import { LookupService } from './lookup.js';
export class Report {
  constructor(private lookup: LookupService) {}
  async names(items: { gradeId: string }[]) {
    const names: string[] = [];
    for (const item of items) {
      const key = item.gradeId;
      const grade = await this.lookup.findGrade(key);
      if (grade) names.push(grade.id);
    }
    return names;
  }
}
