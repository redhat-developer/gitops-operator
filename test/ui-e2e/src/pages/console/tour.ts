import { Page } from '@playwright/test';

const handled = new WeakSet<Page>();

function skipTour(page: Page) {
  return page
    .getByRole('dialog')
    .filter({
      has: page.getByRole('heading', {
        name: /welcome to the (new openshift experience|developer perspective)/i,
      }),
    })
    .getByRole('button', { name: /^skip tour$/i });
}

//tour popup eats the first click
export async function dismissConsoleTour(page: Page) {
  if (handled.has(page)) return;
  handled.add(page);

  //dialog pops in after the route paints so a quick look misses it
  //playwright runs this before the click the dialog would cover
  await page.addLocatorHandler(skipTour(page), async (skip) => {
    await skip.click({ timeout: 15000 });
  });
}
