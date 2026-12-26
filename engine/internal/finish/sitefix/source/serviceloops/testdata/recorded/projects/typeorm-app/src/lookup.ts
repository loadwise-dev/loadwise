import { Repository } from 'typeorm';

export interface Grade {
  id: string;
  stageId: string;
  schoolId: string;
}

export class LookupService {
  constructor(private grades: Repository<Grade>, private tenant: { schoolId(): string }) {}

  async gradeIdsByStage(stageId: string): Promise<string[]> {
    const schoolId = this.tenant.schoolId();
    const rows = await this.grades.find({ where: { schoolId, stageId }, select: ['id'] });
    return rows.map((row) => row.id);
  }

  async findGrade(id: string) {
    return this.grades.findOne({ where: { id } });
  }

  async findGradeBy(id: string): Promise<Grade | null> {
    return this.grades.findOneBy({ id });
  }
}
