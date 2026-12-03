// Dashboard regression checks for KA-90 and KA-88.
export async function run(page, baseUrl) {
  await page.goto(baseUrl, { waitUntil: 'networkidle' });
  const body = await page.textContent('body');
  if (!body || body.trim().length === 0) {
    throw new Error('Dashboard rendered empty body');
  }
}
