import { chromium } from 'playwright';

export async function renderReport(html: string) {
  const browser = await chromium.launch(); // expect: browser-not-closed
  const page = await browser.newPage();
  await page.setContent(html);
  return page.pdf();
}

export async function renderReportWithCleanup(html: string) {
  const browser = await chromium.launch(); // clean: browser-not-closed
  try {
    const page = await browser.newPage();
    await page.setContent(html);
    return await page.pdf();
  } finally {
    await browser.close();
  }
}
