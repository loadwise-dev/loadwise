import { model, Schema, Types } from 'mongoose';

const Account = model('Account', new Schema({ balance: Number }));

export function loadAccount(id: string) {
  return Account.aggregate([{ $match: { _id: id } }]); // expect: mongoose-aggregate-uncast-id
}

export function loadAccountByObjectId(id: string) {
  return Account.aggregate([{ $match: { _id: new Types.ObjectId(id) } }]); // clean: mongoose-aggregate-uncast-id
}
