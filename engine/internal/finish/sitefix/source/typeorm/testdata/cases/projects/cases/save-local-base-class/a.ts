import { Repository } from 'typeorm';
@Entity()
export class Base {
  @DeleteDateColumn() deletedAt!: Date;
}
@Entity()
export class User extends Base {
  @Column() name!: string;
}
export async function rename(users: Repository<User>, id: number, name: string) {
  const user = await users.findOneBy({ id });
  if (!user) throw new Error('missing');
  user.name = name;
  await users.save(user);
}
