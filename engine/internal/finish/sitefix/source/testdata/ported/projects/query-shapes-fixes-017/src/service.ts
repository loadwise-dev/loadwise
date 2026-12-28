import { Repository } from 'typeorm';
import { Model } from 'sequelize';
class Tag { id!: number; }
class Post { id!: number; }
class Profile { id!: number; }
class User { id!: number; posts!: Post[]; tags!: Tag[]; profile!: Profile; }
declare const users: Repository<User>;
class Author extends Model { posts!: Post[]; tags!: Tag[]; profile!: Profile; }
export const run = () => users.find({ relations: ['posts', 'tags'] });