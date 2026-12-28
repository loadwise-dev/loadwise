import { Repository } from 'typeorm';
import { Model } from 'sequelize';
class Tag { id!: number; }
class Post { id!: number; }
class Profile { id!: number; }
class User { id!: number; posts!: Post[]; tags!: Tag[]; profile!: Profile; }
declare const users: Repository<User>;
class Author extends Model { posts!: Post[]; tags!: Tag[]; profile!: Profile; }
export const a = () => users.createQueryBuilder('user')
  .leftJoinAndSelect('user.posts', 'post')
  .leftJoinAndSelect('user.tags', 'tag')
  .getMany();
export const b = () => users.find({ relations: ['posts', 'tags'], relationLoadStrategy: 'join' });