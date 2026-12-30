import { Workbook } from 'exceljs';

declare function loadOrders(tenantId: string): Promise<number>;
declare function loadReturns(tenantId: string): Promise<number>;

export async function totals(tenantId: string) {
  return {
    orders: await loadOrders(tenantId),
    returns: await loadReturns(tenantId), // expect: serial-awaits-in-literal
  };
}

export async function totalsRow(tenantId: string) {
  return [await loadOrders(tenantId), await loadReturns(tenantId)]; // expect: serial-awaits-in-literal
}

export async function parallelTotals(tenantId: string) {
  const [orders, returns] = await Promise.all([loadOrders(tenantId), loadReturns(tenantId)]); // clean: serial-awaits-in-literal
  return { orders, returns };
}

export async function sheetCounts(upload: Uint8Array) {
  const orders = new Workbook();
  const returns = new Workbook();
  await orders.xlsx.load(upload);
  await returns.xlsx.load(upload); // expect: repeated-workbook-decode
  return [orders.getWorksheet('Orders')?.rowCount, returns.getWorksheet('Returns')?.rowCount];
}

export async function countsFromSeparateFiles(ordersFile: Uint8Array, returnsFile: Uint8Array) {
  const orders = new Workbook();
  const returns = new Workbook();
  await orders.xlsx.load(ordersFile);
  await returns.xlsx.load(returnsFile); // clean: repeated-workbook-decode
  return [orders.getWorksheet('Orders')?.rowCount, returns.getWorksheet('Returns')?.rowCount];
}

export async function countsFromOneWorkbook(upload: Uint8Array) {
  const workbook = new Workbook();
  await workbook.xlsx.load(upload); // clean: repeated-workbook-decode
  return [workbook.getWorksheet('Orders')?.rowCount, workbook.getWorksheet('Returns')?.rowCount];
}
