import { PrismaClient } from '@prisma/client';
export class ScoreService {
  constructor(private prisma: PrismaClient) {}
  async add(score: number): Promise<void> {
    await this.prisma.log.create({ data: { score: -score } });
  }
  async addAll(scores: number[]): Promise<void> {
    await this.prisma.log.createMany({ data: scores.map((score) => ({ score: +score })) });
  }
  async record(scores: number[]) {
    for (const score of scores) {
      await this.add(score);
    }
  }
}
