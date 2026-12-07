import { Model } from 'sequelize';

class User extends Model {}

export async function listUsers() {
  return User.findAll({ where: { active: true } });
}
