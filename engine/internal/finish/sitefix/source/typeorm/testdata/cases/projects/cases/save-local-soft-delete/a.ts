import { Repository } from 'typeorm';
@Entity()
export class User {
  @Column() name!: string;
  @DeleteDateColumn() deletedAt!: Date;
}
export async function rename(users: Repository<User>, id: number, name: string) {
  const user = await users.findOneBy({ id });
  if (!user) throw new Error('missing');
  user.name = name;
  await users.save(user);
}
