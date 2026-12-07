import { expect, Page } from '@playwright/test';
import { closeConsoleTour, dismissConsoleTour } from './tour';

const TIMEOUT = 45000;

//core platform is the administrator label
function label(which: 'administrator' | 'developer') {
  return which === 'administrator' ? /^(administrator|core platform)$/i : /^developer$/i;
}

//switcher label is a heading so the button name can be empty
function toggle(page: Page, which: 'administrator' | 'developer') {
  const heading = page.getByRole('heading', { level: 2, name: label(which) });
  return page
    .locator('[data-test-id="perspective-switcher-toggle"]')
    .filter({ has: heading })
    .or(page.getByRole('button').filter({ has: heading }));
}

//console remembers the perspective across sessions
export async function usePerspective(page: Page, which: 'administrator' | 'developer') {
  const admin = toggle(page, 'administrator');
  const developer = toggle(page, 'developer');
  const current = which === 'administrator' ? admin : developer;
  const other = which === 'administrator' ? developer : admin;

  await expect(admin.or(developer).first()).toBeVisible({ timeout: TIMEOUT });
  if (await current.isVisible()) return;

  await dismissConsoleTour(page);
  await closeConsoleTour(page);
  await expect(other).toBeVisible({ timeout: TIMEOUT });
  await expect(other).toBeEnabled({ timeout: TIMEOUT });
  await other.click();
  const choice = page
    .getByRole('menuitem', { name: label(which) })
    .or(page.getByRole('option', { name: label(which) }))
    .or(page.getByRole('link', { name: label(which) }))
    .or(page.getByRole('button', { name: label(which) }));
  await expect(choice.first()).toBeVisible({ timeout: TIMEOUT });
  await expect(choice.first()).toBeEnabled({ timeout: TIMEOUT });
  await choice.first().click();
  //the welcome dialog shows up after the switch
  await closeConsoleTour(page);
  await expect(current).toBeVisible({ timeout: TIMEOUT });
}
