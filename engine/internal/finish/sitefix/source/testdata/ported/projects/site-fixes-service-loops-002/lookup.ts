import { Repository } from 'typeorm';
export class LookupService {
  constructor(private grades: Repository<{ id: string; stageId: string; schoolId: string }>, private tenant: { schoolId(): string }) {}

  async gradeIdsByStage(stageId: string): Promise<string[]> {
    const schoolId = this.tenant.schoolId();
    const rows = await this.grades.find({ where: { schoolId, stageId }, select: ['id',] });
    return rows.map((row) => row.id);
  }

  async findGrade(id: string) {
    return this.grades.findOne({ where: { id } });
  }
}
