import { LookupService } from './lookup.js';
export class Report {
  constructor(private lookup: LookupService) {}
  async names(gradeIds: string[]) {
    const unique = new Set(gradeIds);
    const names: string[] = [];
    for (const id of unique) {
      const grade = await this.lookup.findGrade(id);
      if (grade) names.push(grade.id);
    }
    return names;
  }
}
