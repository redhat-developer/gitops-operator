import { execFileSync } from 'child_process';
import { test, expect } from '../../src/fixtures/monitoring';

//titles are unchanged from 1.20 through 1.23
const GITOPS_DASHBOARDS = ['GitOps (Overview)', 'GitOps / Components', 'GitOps / gRPC Services'];

const REQUIRED_BOARDS = ['gitops-overview', 'gitops-components', 'gitops-grpc'];

function dashboardInstalled(name: string): boolean {
  try {
    //a hung api server must not freeze the worker
    const raw = execFileSync(
      'oc',
      ['get', 'configmap', name, '-n', 'openshift-config-managed', '--request-timeout=15s', '-o', 'json'],
      { encoding: 'utf8', stdio: ['ignore', 'pipe', 'pipe'], timeout: 20000 }
    );
    return JSON.parse(raw).metadata?.labels?.['console.openshift.io/dashboard'] === 'true';
  } catch (error) {
    const timedOut =
      !!error &&
      typeof error === 'object' &&
      ((error as { code?: string }).code === 'ETIMEDOUT' || (error as { killed?: boolean }).killed === true);
    if (timedOut) throw error;

    const stderr =
      error && typeof error === 'object' && 'stderr' in error ? String(error.stderr) : String(error);
    if (stderr.includes('NotFound')) return false;
    throw error;
  }
}

test.describe('GitOps Observe dashboards', () => {
  test('lists the GitOps dashboards and opens Overview', async ({ dashboardsPage }) => {
    for (const name of REQUIRED_BOARDS) {
      expect(dashboardInstalled(name), `${name} is not installed in openshift-config-managed`).toBe(true);
    }

    await dashboardsPage.open();
    await dashboardsPage.useAllProjects();

    for (const title of GITOPS_DASHBOARDS) {
      await dashboardsPage.showDashboard(title);
    }

    await dashboardsPage.selectDashboard('GitOps (Overview)');
    //url is the selected board. the typeahead text is also the filter
    await expect(dashboardsPage.page).toHaveURL(/\/monitoring\/dashboards\/gitops-overview(?:[/?#]|$)/);
    await dashboardsPage.expectPanel(/^health status$/i);
  });

  test('lists the GitOps Rollouts dashboard when it is installed', async ({ dashboardsPage }) => {
    test.skip(
      !dashboardInstalled('gitops-rollouts'),
      'GitOps / Rollouts dashboard is not installed on this cluster'
    );

    await dashboardsPage.open();
    await dashboardsPage.useAllProjects();
    await dashboardsPage.showDashboard('GitOps / Rollouts');
  });
});
