import { DataTypes, Model } from 'sequelize';

class User extends Model {}
User.init({ name: DataTypes.STRING }, { modelName: 'user' });

export async function listUsers() {
  return User.findAll({ where: { active: true } });
}
