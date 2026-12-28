import { LookupService } from './lookup.js';

export class Curriculum {
  constructor(private lookup: LookupService) {}

  async allowed(stageIds: string[]) {
    const lists = await Promise.all(stageIds.map((stageId) => this.lookup.gradeIdsByStage(stageId)));
    return lists.flat();
  }

  async names(items: { gradeId: string }[]) {
    const names: string[] = [];
    for (const item of items) {
      const grade = await this.lookup.findGrade(item.gradeId);
      if (grade) names.push(grade.id);
    }
    return names;
  }

  async unique(gradeIds: string[]) {
    const unique = new Set(gradeIds);
    const names: string[] = [];
    for (const id of unique) {
      const grade = await this.lookup.findGradeBy(id);
      if (grade) names.push(grade.id);
    }
    return names;
  }
}
