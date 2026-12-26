import { Repository } from 'typeorm';
import { Model } from 'sequelize';
class Tag { id!: number; }
class Post { id!: number; }
class Profile { id!: number; }
class User { id!: number; posts!: Post[]; tags!: Tag[]; profile!: Profile; }
declare const users: Repository<User>;
class Author extends Model { posts!: Post[]; tags!: Tag[]; profile!: Profile; }
Author.hasMany(Post);
Author.hasMany(Tag);
export const a = () => Author.findAll({ include: [{ model: Post }, Tag] });
export const b = () => Author.findAll({ include: [Post, { model: Tag, required: false }] });