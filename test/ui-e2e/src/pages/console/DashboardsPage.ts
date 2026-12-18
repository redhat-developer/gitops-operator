import { expect, Locator, Page } from '@playwright/test';
import { usePerspective } from './perspective';
import { closeConsoleTour, dismissConsoleTour } from './tour';
import { consoleUrl } from './url';

//configmap name is the board segment in the admin url
const BOARD_SLUG: Record<string, string> = {
  'GitOps (Overview)': 'gitops-overview',
  'GitOps / Components': 'gitops-components',
  'GitOps / gRPC Services': 'gitops-grpc',
  'GitOps / Rollouts': 'gitops-rollouts',
};

function escapeRegex(value: string) {
  return value.replace(/[.*+?^${}()|[\]\\]/g, '\\$&');
}

function transientNavigation(error: unknown) {
  const message = error instanceof Error ? error.message : String(error);
  return message.includes('ERR_TOO_MANY_RETRIES');
}

export class DashboardsPage {
  readonly page: Page;

  constructor(page: Page) {
    this.page = page;
  }

  private get dropdown() {
    return this.page.locator('[data-test="dashboard-dropdown"]');
  }

  private dashboardsUrl() {
    //ignored on consoles that have no project filter
    return consoleUrl('/monitoring/dashboards?openshift-project=%23ALL_NS%23');
  }

  private optionName(title: string) {
    //) is not a word char so a word boundary misses overview once the tag is in the name
    return new RegExp(`^\\s*${escapeRegex(title)}(?:\\s|$)`, 'i');
  }

  //older consoles keep the menu in the dropdown. later consoles portal the listbox
  //typeahead mints a new listbox id on each render so a pre-click id never appears
  private async menu(): Promise<Locator> {
    const combo = this.dropdown.getByRole('combobox');
    if ((await combo.count()) > 0) return this.page.getByRole('listbox');
    return this.dropdown.locator('.pf-c-select__menu, .pf-v5-c-select__menu');
  }

  private optionIn(menu: Locator, title: string) {
    const name = this.optionName(title);
    return menu
      .getByRole('option', { name })
      .or(menu.locator('.pf-c-select__menu-item, .pf-v5-c-select__menu-item').filter({ hasText: name }))
      .first();
  }

  async open() {
    await dismissConsoleTour(this.page);
    await this.openAddress(consoleUrl('/'));
    await usePerspective(this.page, 'administrator');
    await this.gotoDashboards();
    await this.onAdministratorDashboards();
  }

  //chrome exhausts its own retries while the console is up. try the address once more
  private async openAddress(url: string) {
    try {
      await this.page.goto(url, { waitUntil: 'domcontentloaded' });
    } catch (error) {
      if (!transientNavigation(error)) throw error;
      await this.page.goto(url, { waitUntil: 'domcontentloaded' });
    }
  }

  private async gotoDashboards() {
    await this.openAddress(this.dashboardsUrl());
    const landed = await this.dashboardOrDeveloper();
    if (landed !== 'developer') return;
    await usePerspective(this.page, 'administrator');
    await this.openAddress(this.dashboardsUrl());
  }

  //saved developer perspective redirects this url. the shell paints before the plugin
  private async dashboardOrDeveloper(): Promise<'dashboards' | 'developer'> {
    await expect(this.page).toHaveURL(/\/(?:dev-monitoring|monitoring\/dashboards)(?:[/?#]|$)/, {
      timeout: 15000,
    });
    return /\/dev-monitoring(?:\/|$)/.test(this.page.url()) ? 'developer' : 'dashboards';
  }

  //page bar only. the grafana namespace variable is a different control
  private projectBar() {
    return this.page.locator('main [data-test-id="namespace-bar-dropdown"] button').first();
  }

  private dashboardsAddress() {
    return /\/monitoring\/dashboards(?:[/?#]|$)/.test(this.page.url());
  }

  private developerMonitoring() {
    return /\/dev-monitoring(?:\/|$)/.test(this.page.url());
  }

  //developer all projects is the project list and that page has no dashboard menu
  private async onAdministratorDashboards() {
    await this.settleOnDashboards();
    const first = await this.watchDashboardMenu(20000);
    if (first === 'ready') return;
    //empty main on the dashboards address. one refresh is the user action
    if (first === 'loading') await this.page.reload({ waitUntil: 'domcontentloaded' });
    await this.settleOnDashboards();
    const second = await this.watchDashboardMenu(45000);
    if (second === 'ready') return;
    //a restored console perspective can steal the url after it first matches
    if (second !== 'loading') await this.settleOnDashboards();
    await expect(this.dropdown).toBeVisible({ timeout: 15000 });
  }

  private async settleOnDashboards() {
    await usePerspective(this.page, 'administrator');
    if (!this.dashboardsAddress()) await this.gotoDashboards();
    if (this.developerMonitoring()) {
      await usePerspective(this.page, 'administrator');
      await this.openAddress(this.dashboardsUrl());
    }
    await expect(this.page).toHaveURL(/\/monitoring\/dashboards(?:[/?#]|$)/, { timeout: 15000 });
    await closeConsoleTour(this.page);
  }

  //ready once the menu is on the dashboards page. loading means the address stayed and the menu never painted
  private async watchDashboardMenu(timeout: number): Promise<'ready' | 'redirected' | 'away' | 'loading'> {
    let state: 'ready' | 'redirected' | 'away' | 'loading' = 'loading';
    try {
      await expect
        .poll(
          async () => {
            if (this.developerMonitoring()) {
              state = 'redirected';
              return true;
            }
            if (!this.dashboardsAddress()) {
              state = 'away';
              return true;
            }
            if (await this.dropdown.isVisible()) {
              state = 'ready';
              return true;
            }
            state = 'loading';
            return false;
          },
          { timeout }
        )
        .toBe(true);
    } catch {
      state = 'loading';
    }
    return state;
  }

  //a saved console project hides cluster boards. some consoles have no project bar
  async useAllProjects() {
    await this.onAdministratorDashboards();

    const bar = this.projectBar();
    //the bar is on screen with the menu on consoles that have one
    if (!(await bar.isVisible())) return;

    await expect(bar).toBeEnabled({ timeout: 15000 });
    const label = (await bar.innerText()).replace(/\s+/g, ' ');
    if (/all (projects|namespaces)/i.test(label)) return;

    await bar.click();
    const choice = this.page
      .locator('[data-test="namespace-dropdown-menu"] [data-test="dropdown-menu-item-link"]')
      .filter({ hasText: /^all projects$/i });
    await expect(choice).toBeVisible({ timeout: 15000 });
    await expect(choice).toBeEnabled({ timeout: 15000 });
    await choice.click();
    //choosing all projects rebuilds the bar and the dashboard menu
    await expect(bar).toContainText(/all (projects|namespaces)/i, { timeout: 15000 });
    await closeConsoleTour(this.page);
    await expect(this.dropdown).toBeVisible({ timeout: 45000 });
  }

  async listDashboards(): Promise<string[]> {
    const menu = await this.openMenu();
    const options = menu
      .getByRole('option')
      .or(menu.locator('.pf-c-select__menu-item, .pf-v5-c-select__menu-item'));
    await expect(options.first()).toBeVisible();

    const titles: string[] = [];
    const count = await options.count();
    for (let i = 0; i < count; i++) {
      const title = (await options.nth(i).innerText())
        .split('\n')
        .map((line) => line.trim())
        .find(Boolean);
      if (title && title !== 'No results found' && !titles.includes(title)) titles.push(title);
    }
    return titles;
  }

  async showDashboard(title: string) {
    await this.reveal(title);
  }

  async selectDashboard(title: string) {
    const filtered = await this.reveal(title);
    const option = this.optionIn(await this.menu(), title);
    await expect(option).toBeVisible({ timeout: 15000 });
    await expect(option).toBeEnabled({ timeout: 15000 });
    await option.click();

    const slug = BOARD_SLUG[title];
    if (slug) {
      await expect(this.page).toHaveURL(new RegExp(`/monitoring/dashboards/${slug}(?:[/?#]|$)`));
      return;
    }
    //typeahead value is the filter until the menu closes on a board we cannot name from the url
    if (filtered) {
      await this.expectMenuClosed();
      return;
    }
    await this.expectDisplayed(title);
  }

  //page banner only. a missed card query is still the board
  async expectPanel(title: RegExp) {
    await expect(this.page.getByText(/error loading dashboards/i)).toBeHidden();
    await expect(this.page.getByText(title).first()).toBeVisible({ timeout: 15000 });
  }

  async selectedDashboard(): Promise<string> {
    const combo = this.dropdown.getByRole('combobox');
    if ((await combo.count()) > 0) return (await combo.inputValue()).trim();

    const toggle = this.dropdown.locator('.pf-c-select__toggle-text, .pf-v5-c-select__toggle-text').first();
    if ((await toggle.count()) > 0) return (await toggle.innerText()).replace(/\s+/g, ' ').trim();

    const buttonText = (await this.dropdown.locator('button').first().innerText()).trim();
    return buttonText.split('\n')[0]?.trim() ?? buttonText;
  }

  //true when the typeahead itself was used to filter
  private async reveal(title: string): Promise<boolean> {
    const menu = await this.openMenu();
    const option = this.optionIn(menu, title);
    if (await option.isVisible()) return false;
    await this.filter(title);
    await expect(option).toBeVisible({ timeout: 15000 });
    return (await this.dropdown.getByRole('combobox').count()) > 0;
  }

  private async openMenu(): Promise<Locator> {
    await expect(this.dropdown).toBeVisible();
    const menu = await this.menu();
    if (await menu.isVisible()) return menu;

    const combo = this.dropdown.getByRole('combobox');
    const opener = (await combo.count()) > 0 ? combo : this.dropdown.locator('button').first();
    await expect(opener).toBeVisible({ timeout: 15000 });
    await expect(opener).toBeEnabled({ timeout: 15000 });
    await opener.click();
    await expect(menu).toBeVisible();
    return menu;
  }

  private async filter(title: string) {
    const combo = this.dropdown.getByRole('combobox');
    const input =
      (await combo.count()) > 0 ? combo : this.dropdown.getByPlaceholder(/filter options/i);
    await input.fill(title);
  }

  private async expectDisplayed(title: string) {
    const name = new RegExp(escapeRegex(title), 'i');
    const combo = this.dropdown.getByRole('combobox');
    if ((await combo.count()) > 0) {
      await expect(combo).not.toHaveAttribute('aria-expanded', 'true');
      await expect(combo).toHaveValue(name);
      return;
    }
    await expect(
      this.dropdown.locator('.pf-c-select__toggle-text, .pf-v5-c-select__toggle-text').first()
    ).toContainText(name);
  }

  private async expectMenuClosed() {
    const combo = this.dropdown.getByRole('combobox');
    if ((await combo.count()) > 0) {
      await expect(combo).not.toHaveAttribute('aria-expanded', 'true');
      return;
    }
    await expect(this.dropdown.locator('.pf-c-select__menu, .pf-v5-c-select__menu')).toBeHidden();
  }
}
