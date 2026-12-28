import { Entity, PrimaryGeneratedColumn, Column, Repository } from 'typeorm';

@Entity()
export class User {
  @PrimaryGeneratedColumn()
  id!: number;

  @Column()
  name!: string;

  @Column()
  visits!: number;
}

export async function listUsers(repo: Repository<User>) {
  return repo.find();
}

export async function listActiveUsers(repo: Repository<User>) {
  return repo.find({ where: { name: 'a' } });
}

export async function countUsers(repo: Repository<User>) {
  return (await repo.find({ where: { name: 'a' } })).length;
}

export async function hasUser(repo: Repository<User>, id: number) {
  const existing = await repo.findOneBy({ id });
  if (existing) {
    return true;
  }
  return false;
}

export async function updateUser(repo: Repository<User>, id: number, name: string) {
  const user = await repo.findOne({ where: { id } });
  if (!user) throw new Error('missing');
  user.name = name;
  user.visits += 1;
  await repo.save(user);
}

export async function unusedCount(repo: Repository<User>) {
  const [users, _total] = await repo.findAndCount();
  return users;
}
