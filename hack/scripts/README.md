### OLM install on a local k3d cluster

`make olm-deploy-k3d` builds the operator, bundle and catalog images and installs the operator through OLM on a local [k3d](https://k3d.io) cluster. It needs `k3d`, `kubectl` and Docker or Podman.

On the first run it creates a registry, a cluster and the OLM installation. Later runs reuse them and only rebuild and reinstall the operator. It also installs the `monitoring.coreos.com` CRDs (ServiceMonitor, Prometheus, PrometheusRule), which OpenShift provides and the operator needs. Images are pushed as `localhost:5050/gitops-operator*`, so no `/etc/hosts` entry is needed.

| Variable | Default |
|----------|---------|
| `K3D_CLUSTER` | `gitops-olm` |
| `K3D_REGISTRY` | `gitops-olm-registry` |
| `K3D_REGISTRY_PORT` | `5050` |

To start over, run `k3d cluster delete gitops-olm && k3d registry delete k3d-gitops-olm-registry`.

### Non-OLM operator: Ginkgo E2E tests

When the operator is installed without OLM (for example via a plain `Deployment` in `openshift-gitops-operator`), run the OpenShift E2E suite with `NON_OLM=true` so tests that require a `Subscription` or productized images are skipped.

From the repository root:

```bash
NON_OLM=true make e2e-tests-sequential-ginkgo
# and/or
NON_OLM=true make e2e-tests-parallel-ginkgo
```

See `test/openshift/e2e/README.md` for full options (`LOCAL_RUN`, `SKIP_HA_TESTS`, and so on).
