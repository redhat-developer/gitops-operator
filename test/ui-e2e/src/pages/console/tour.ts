import { expect, Page } from '@playwright/test';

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

//click skip only once the button can take the click. returns as soon as the dialog is gone
export async function closeConsoleTour(page: Page) {
  const skip = skipTour(page);
  await expect(async () => {
    //handler already clicks skip. a second click waits for a button that is gone
    if (!handled.has(page) && (await skip.isVisible())) await skip.click({ timeout: 5000 });
    await expect(skip).toBeHidden();
  }).toPass({ timeout: 15000 });
}

//tour popup eats the first click
export async function dismissConsoleTour(page: Page) {
  if (handled.has(page)) return;
  handled.add(page);

  //dialog pops in after the route paints so a quick look misses it
  //playwright runs this before the click the dialog would cover
  //keep the click short so an expect is not aborted while this runs
  await page.addLocatorHandler(skipTour(page), async (skip) => {
    await skip.click({ timeout: 5000 });
  });
}
