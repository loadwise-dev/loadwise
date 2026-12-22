import { Repository } from 'typeorm';
declare const repo: Repository<object>;
export const total = await repo.count();
export const items = await repo.find({ skip: 0, take: 10 });
