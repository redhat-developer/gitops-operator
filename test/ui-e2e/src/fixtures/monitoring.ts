import { execSync } from 'child_process';
import { mkdtempSync, writeFileSync } from 'fs';
import { tmpdir } from 'os';
import { join } from 'path';
import { test as base, expect } from '@playwright/test';
import { DashboardsPage } from '../pages/console/DashboardsPage';
import { MetricsPage } from '../pages/console/MetricsPage';
import {
  ArgoCDInstance,
  deleteArgoCDInstance,
  resolveArgoCDInstance,
} from '../utils/argocd-instance';

const SETTINGS_NS = 'openshift-console-user-settings';

type Perspective = { id?: string; visibility?: { state?: string } };

//turn the dev perspective on when the console has it disabled
function enableDeveloperPerspective() {
  const cluster = JSON.parse(
    execSync('oc get console.operator.openshift.io cluster -o json', { encoding: 'utf8' })
  );
  const perspectives: Perspective[] = cluster.spec?.customization?.perspectives ?? [];
  const dev = perspectives.find((item) => item.id === 'dev');
  if (dev?.visibility?.state !== 'Disabled') {
    console.log('   -> Developer perspective already available.');
    return;
  }

  dev.visibility = { ...dev.visibility, state: 'Enabled' };
  const dir = mkdtempSync(join(tmpdir(), 'console-perspective-'));
  const patchFile = join(dir, 'patch.json');
  writeFileSync(patchFile, JSON.stringify({ spec: { customization: { perspectives } } }));

  console.log('   -> Enabling developer perspective...');
  const before = execSync(
    'oc get deployment console -n openshift-console -o jsonpath={.metadata.generation}',
    { encoding: 'utf8' }
  ).trim();
  execSync(`oc patch console.operator.openshift.io cluster --type=merge --patch-file=${patchFile}`, {
    stdio: 'inherit',
  });

  const deadline = Date.now() + 5 * 60 * 1000;
  while (Date.now() < deadline) {
    //replica counts lie until this generation is observed
    //surge keeps an old pod available until it is gone
    const status = execSync(
      `oc get deployment console -n openshift-console -o jsonpath='{.metadata.generation}{" "}{.status.observedGeneration}{" "}{.status.replicas}{" "}{.status.updatedReplicas}{" "}{.status.availableReplicas}{" "}{.spec.replicas}'`,
      { encoding: 'utf8' }
    ).trim();
    const [generation, observed, current, updated, available, desired] = status.split(' ');
    if (
      Number(generation) > Number(before) &&
      observed === generation &&
      desired !== '' &&
      current === desired &&
      updated === desired &&
      available === desired
    ) {
      console.log('   -> Developer perspective enabled.');
      return;
    }
    execSync('sleep 5');
  }

  throw new Error('console did not finish restarting after enabling the developer perspective');
}

type MonitoringFixtures = {
  dashboardsPage: DashboardsPage;
  metricsPage: MetricsPage;
  userDefinedArgoCD: ArgoCDInstance;
};

type MonitoringWorker = {
  //dev metrics sticks kubeadmin on the developer perspective
  consoleSettings: void;
};

function settingsName() {
  const user = process.env.CLUSTER_USER || 'kubeadmin';
  const safe = user.toLowerCase().replace(/[^a-z0-9-]/g, '-');
  if (!/^[a-z0-9-]+$/.test(safe)) {
    throw new Error(`cannot resolve console user settings for ${user}`);
  }
  return `user-settings-${safe}`;
}

function readSettings(): Record<string, string> | null {
  try {
    const raw = execSync(`oc get configmap ${settingsName()} -n ${SETTINGS_NS} -o json`, {
      encoding: 'utf8',
      stdio: ['ignore', 'pipe', 'pipe'],
    });
    const data = JSON.parse(raw).data;
    return data && typeof data === 'object' ? (data as Record<string, string>) : {};
  } catch (error) {
    const stderr =
      error && typeof error === 'object' && 'stderr' in error ? String(error.stderr) : String(error);
    if (stderr.includes('NotFound')) return null;
    throw error;
  }
}

function restoreSettings(before: Record<string, string> | null) {
  const after = readSettings();
  if (JSON.stringify(after) === JSON.stringify(before)) return;

  const name = settingsName();
  if (before === null) {
    execSync(`oc delete configmap ${name} -n ${SETTINGS_NS} --ignore-not-found`, { stdio: 'inherit' });
    return;
  }

  const dir = mkdtempSync(join(tmpdir(), 'console-user-settings-'));
  const patchFile = join(dir, 'patch.json');
  if (after === null) {
    writeFileSync(
      patchFile,
      JSON.stringify({
        apiVersion: 'v1',
        kind: 'ConfigMap',
        metadata: { name, namespace: SETTINGS_NS },
        data: before,
      })
    );
    execSync(`oc apply -f ${patchFile}`, { stdio: 'inherit' });
    return;
  }

  writeFileSync(patchFile, JSON.stringify([{ op: 'replace', path: '/data', value: before }]));
  execSync(`oc patch configmap ${name} -n ${SETTINGS_NS} --type=json --patch-file=${patchFile}`, {
    stdio: 'inherit',
  });
}

export const test = base.extend<MonitoringFixtures, MonitoringWorker>({
  consoleSettings: [
    async ({}, use) => {
      enableDeveloperPerspective();
      const before = readSettings();
      try {
        await use();
      } finally {
        restoreSettings(before);
      }
    },
    { scope: 'worker', auto: true },
  ],

  dashboardsPage: async ({ page }, use) => {
    await use(new DashboardsPage(page));
  },

  metricsPage: async ({ page }, use) => {
    await use(new MetricsPage(page));
  },

  //fresh argocd takes ages to get a servicemonitor
  userDefinedArgoCD: [
    async ({}, use) => {
      const instance = await resolveArgoCDInstance();
      try {
        await use(instance);
      } finally {
        deleteArgoCDInstance(instance);
      }
    },
    { timeout: 13 * 60 * 1000 },
  ],
});

export { expect };
export type { ArgoCDInstance };
