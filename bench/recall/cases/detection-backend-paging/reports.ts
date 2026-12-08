// Report pages that return a total with each page. Positives await the count before the page;
// negatives start both together or count a different filter.
import { Model } from 'sequelize';
import { MongoClient } from 'mongodb';

class Report extends Model {}
const invoices = new MongoClient(process.env.MONGO_URL ?? '').db().collection('invoices');

export async function reportPage(ownerId: number, offset: number) {
  const total = await Report.count({ where: { ownerId } }); // expect: count-then-page-serial
  const rows = await Report.findAll({ where: { ownerId }, offset, limit: 20 });
  return { rows, total };
}

export async function reportPageTogether(ownerId: number, offset: number) {
  const [total, rows] = await Promise.all([
    Report.count({ where: { ownerId } }), // clean: count-then-page-serial
    Report.findAll({ where: { ownerId }, offset, limit: 20 }),
  ]);
  return { rows, total };
}

export async function invoicePage(customerId: string, skip: number) {
  const total = await invoices.countDocuments({ customerId }); // expect: count-then-page-serial
  const rows = await invoices.find({ customerId }).sort({ _id: -1 }).skip(skip).limit(20).toArray();
  return { rows, total };
}

export async function invoicePageAllCustomers(customerId: string, skip: number) {
  const total = await invoices.countDocuments({}); // clean: count-then-page-serial
  const rows = await invoices.find({ customerId }).skip(skip).limit(20).toArray();
  return { rows, total };
}
