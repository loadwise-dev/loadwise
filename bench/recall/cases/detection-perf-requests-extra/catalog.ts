import { Column, Entity, PrimaryGeneratedColumn, Repository } from 'typeorm';

@Entity()
export class Listing {
  @PrimaryGeneratedColumn() id!: number;
  @Column() title!: string;
  @Column() category!: string;
  @Column('text') description!: string;
}

declare const listings: Repository<Listing>;

export async function listingExists(id: number) {
  return !!(await listings.findOneBy({ id })); // expect: typeorm-existence-materialization
}

export async function categoryState(category: string) {
  if (await listings.findOne({ where: { category } })) return 'available'; // expect: typeorm-existence-materialization
  return 'empty';
}

export async function listingTitle(id: number) {
  const listing = await listings.findOneBy({ id }); // clean: typeorm-existence-materialization
  return listing?.title;
}

export function hasCategory(category: string) {
  return listings.exists({ where: { category } }); // clean: typeorm-existence-materialization
}

export async function titles(category: string) {
  const rows = await listings.find({ where: { category } }); // expect: typeorm-wide-projection
  return rows.map((row) => ({ id: row.id, title: row.title }));
}

export async function projectedTitles(category: string) {
  const rows = await listings.find({ where: { category }, select: { id: true, title: true } }); // clean: typeorm-wide-projection
  return rows.map((row) => ({ id: row.id, title: row.title }));
}

export async function descriptions(category: string) {
  const rows = await listings.find({ where: { category } }); // clean: typeorm-wide-projection
  return rows.map((row) => ({ id: row.id, text: row.description }));
}

export async function latestListings(category: string, take: number) {
  const [rows] = await listings.findAndCount({ where: { category }, take }); // expect: typeorm-unused-count
  return rows;
}

export async function categoryExport(category: string) {
  const [rows] = await listings.findAndCountBy({ category }); // expect: typeorm-unused-count
  return rows;
}

export async function listingPage(category: string, take: number) {
  const [rows, total] = await listings.findAndCount({ where: { category }, take }); // clean: typeorm-unused-count
  return { rows, total };
}

export async function renameListing(id: number, title: string) {
  const listing = await listings.findOneBy({ id });
  if (!listing) return;
  listing.title = title;
  await listings.save(listing); // expect: typeorm-load-then-save
}

export async function renameListingDirectly(id: number, title: string) {
  await listings.update({ id }, { title }); // clean: typeorm-load-then-save
}

export async function appendSuffix(id: number, suffix: string) {
  const listing = await listings.findOneBy({ id });
  if (!listing) return;
  listing.title += suffix;
  await listings.save(listing); // clean: typeorm-load-then-save
}
