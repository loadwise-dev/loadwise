import { Repository, Column, Entity } from 'typeorm';
@Entity()
class User {
  @Column() id!: number;
  @Column() lastLoginAt!: Date;
  @Column() tokenVersion!: number;
}
declare const users: Repository<User>;
declare const stamp: Date;
export async function run(id: number) {
  const user = await users.findOne({ where: { id } });
  user.lastLoginAt = stamp;
  user.tokenVersion += 1;
  await users.save(user);
}