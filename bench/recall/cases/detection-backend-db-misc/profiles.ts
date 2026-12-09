// Profile edits on Sequelize and Mongoose. The positives load a record only to change one field and save
// it; the negatives write with one update or return the loaded record.
import { DataTypes, Model, Sequelize } from 'sequelize';
import { model, Schema } from 'mongoose';

const sequelize = new Sequelize(process.env.DATABASE_URL ?? '');

class Member extends Model {
  declare id: number;
  declare nickname: string;
}
Member.init({ id: { type: DataTypes.INTEGER, primaryKey: true }, nickname: DataTypes.STRING }, { sequelize });

interface Profile {
  bio: string;
  visits: number;
}
const Profile = model<Profile>('Profile', new Schema<Profile>({ bio: String, visits: Number }));

export async function renameMember(id: number, nickname: string) {
  const member = await Member.findByPk(id);
  if (!member) throw new Error('member not found');
  member.nickname = nickname;
  await member.save(); // expect: orm-load-then-save
}

export async function renameMemberInPlace(id: number, nickname: string) {
  const [count] = await Member.update({ nickname }, { where: { id } }); // clean: orm-load-then-save
  if (!count) throw new Error('member not found');
}

export async function updateBio(id: string, bio: string) {
  const profile = await Profile.findById(id);
  if (!profile) return;
  profile.bio = bio;
  await profile.save(); // expect: orm-load-then-save
}

export async function updateBioAndReturn(id: string, bio: string) {
  const profile = await Profile.findById(id);
  if (!profile) return null;
  profile.bio = bio;
  await profile.save(); // clean: orm-load-then-save
  return profile;
}

class UntypedMember extends Model {}
UntypedMember.init({ nickname: DataTypes.STRING }, { sequelize });

class SearchView extends Model {}
SearchView.init({ nickname: DataTypes.VIRTUAL }, { sequelize });

export async function renameUntypedMember(id: number, newNickname: string) {
  const member = await UntypedMember.findByPk(id);
  if (member == null) return;
  member.nickname = newNickname;
  await member.save(); // expect: orm-load-then-save
}

export async function changeVirtual(id: number, newNickname: string) {
  const member = await SearchView.findByPk(id);
  if (member == null) return;
  member.nickname = newNickname;
  await member.save(); // clean: orm-load-then-save
}
