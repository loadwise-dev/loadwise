import { LookupService } from './lookup.js';
export class Curriculum {
  constructor(private lookup: LookupService) {}
  async allowed(stageIds: string[]) {
    const lists = await Promise.all(stageIds.map((stageId) => this.lookup.gradeIdsByStage(stageId)));
    return lists.flat();
  }
}
