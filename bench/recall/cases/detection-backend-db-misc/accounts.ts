// Account lookups on the MongoDB driver. The positive matches `_id` against the raw route string in a
// collection that the same file filters by ObjectId; the negatives wrap the id or use a fixed string id.
import { MongoClient, ObjectId } from 'mongodb';

const db = new MongoClient(process.env.MONGO_URL ?? '').db();
const accounts = db.collection('accounts');

export async function closeAccount(id: string) {
  if (!ObjectId.isValid(id)) return false;
  const result = await accounts.updateOne({ _id: new ObjectId(id) }, { $set: { closed: true } });
  return result.matchedCount === 1;
}

export async function findAccount(id: string) {
  return accounts.findOne({ _id: id }); // expect: mongodb-uncast-id
}

export async function findAccountById(id: string) {
  return accounts.findOne({ _id: new ObjectId(id) }); // clean: mongodb-uncast-id
}

export async function defaultSettings() {
  return accounts.findOne({ _id: 'defaults' }); // clean: mongodb-uncast-id
}

type AccountId = ObjectId;
const typedAccounts = db.collection<{ _id: AccountId }>('typedAccounts');

export function matchAccountOutsideList(ids: readonly string[]) {
  const filter = { $and: [{ _id: { $nin: ids } }] }; // expect: mongodb-uncast-id
  return typedAccounts.findOne(filter);
}

export function matchAccountOutsideObjectIds(ids: readonly ObjectId[]) {
  const filter = { $and: [{ _id: { $nin: ids } }] }; // clean: mongodb-uncast-id
  return typedAccounts.findOne(filter);
}
