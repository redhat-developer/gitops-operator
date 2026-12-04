#!/usr/bin/env bash
# https://github.com/olivergondza/bash-strict-mode
set -eEuo pipefail
trap 's=$?; echo >&2 "$0: Error on line "$LINENO": $BASH_COMMAND"; exit $s' ERR

# Builds the operator, bundle and catalog images, pushes them to a local k3d registry, and installs the
# operator through OLM on a local k3d cluster. The registry and the cluster are created when missing.
#
# Images are named localhost:$K3D_REGISTRY_PORT/..., which the host can push to without extra setup. The
# cluster resolves the same names through a registry mirror pointing at the registry container.

K3D_CLUSTER="${K3D_CLUSTER:-gitops-olm}"
K3D_REGISTRY="${K3D_REGISTRY:-gitops-olm-registry}"
K3D_REGISTRY_PORT="${K3D_REGISTRY_PORT:-5050}"
export IMAGE="${IMAGE:-localhost:${K3D_REGISTRY_PORT}/gitops-operator}"

CONTEXT="k3d-${K3D_CLUSTER}"
CATALOG_NAMESPACE="olm"
SUBSCRIPTION_NAME="openshift-gitops-operator"
OPERATOR_NAMESPACE="openshift-gitops-operator"
VERSION="$(git describe --tags --dirty | sed 's/^v//')-$(date '+%Y%m%d-%H%M%S')"

function kc() {
    kubectl --context "$CONTEXT" "$@"
}

function ensure_cluster() {
    # k3d prefixes the names of the containers it creates with "k3d-".
    if ! k3d registry list "k3d-${K3D_REGISTRY}" >/dev/null 2>&1; then
        k3d registry create "$K3D_REGISTRY" --port "$K3D_REGISTRY_PORT"
    fi

    if ! k3d cluster list "$K3D_CLUSTER" >/dev/null 2>&1; then
        local registries
        registries="$(mktemp)"
        cat > "$registries" <<EOF
mirrors:
  "localhost:${K3D_REGISTRY_PORT}":
    endpoint:
      - http://k3d-${K3D_REGISTRY}:5000
EOF
        k3d cluster create "$K3D_CLUSTER" --registry-use "k3d-${K3D_REGISTRY}:5000" --registry-config "$registries" --wait
        rm -f "$registries"
    fi
}

function ensure_olm() {
    if kc get crd catalogsources.operators.coreos.com >/dev/null 2>&1; then
        echo >&2 "OLM is already installed"
        return 0
    fi
    make operator-sdk
    # operator-sdk only reads KUBECONFIG, so point it at this cluster explicitly.
    KUBECONFIG="$(k3d kubeconfig write "$K3D_CLUSTER")" bin/operator-sdk olm install
}

function ensure_monitoring_crds() {
    # OpenShift has the monitoring.coreos.com CRDs, k3d does not. The bundle ships a ServiceMonitor, so OLM fails the
    # install without its CRD, and once the API group exists the operator also watches Prometheus and PrometheusRule.
    # The version matches github.com/prometheus-operator/prometheus-operator/pkg/apis/monitoring in go.mod.
    local base="https://raw.githubusercontent.com/prometheus-operator/prometheus-operator/v0.95.2/example/prometheus-operator-crd"
    for crd in servicemonitors prometheuses prometheusrules; do
        kc apply --server-side -f "${base}/monitoring.coreos.com_${crd}.yaml"
    done
}

function build_bundles() {
    export VERSION
    make build docker-build docker-push bundle bundle-build bundle-push catalog-build catalog-push
}

function install_catalog_source() {
    kc apply -f - <<EOF
apiVersion: operators.coreos.com/v1alpha1
kind: CatalogSource
metadata:
    name: devel-gitops-service-source
    namespace: $CATALOG_NAMESPACE
spec:
    displayName: 'GITOPS DEVEL'
    publisher: 'GITOPS DEVEL'
    sourceType: grpc
    image: '${IMAGE}-catalog:v${VERSION}'
EOF

    local state=''
    for i in $(seq 1 30); do
        echo >&2 "Waiting for catalog source to be ready... ($i)"
        state=$(kc get CatalogSource devel-gitops-service-source -n "$CATALOG_NAMESPACE" -o jsonpath='{.status.connectionState.lastObservedState}' --ignore-not-found)
        if [ "$state" == "READY" ]; then
            echo >&2 "Catalog source is ready"
            return 0
        fi
        sleep 5
    done

    echo >&2 "Timeout waiting for catalog source to be ready. Current state: ${state:-unknown}"
    kc get pods -n "$CATALOG_NAMESPACE" >&2
    return 1
}

function delete_operator() {
    kc delete subscription "$SUBSCRIPTION_NAME" -n "$OPERATOR_NAMESPACE" --ignore-not-found
    kc delete operatorgroup --all -n "$OPERATOR_NAMESPACE" --ignore-not-found
    kc delete csv -n "$OPERATOR_NAMESPACE" -l "operators.coreos.com/${SUBSCRIPTION_NAME}.${OPERATOR_NAMESPACE}" --ignore-not-found
    kc delete ns "$OPERATOR_NAMESPACE" --ignore-not-found
}

function install_operator() {
    kc create ns "$OPERATOR_NAMESPACE"
    kc apply -f - <<EOF
apiVersion: operators.coreos.com/v1
kind: OperatorGroup
metadata:
  name: openshift-gitops-operator-devel
  namespace: $OPERATOR_NAMESPACE
spec:
  upgradeStrategy: Default
---
apiVersion: operators.coreos.com/v1alpha1
kind: Subscription
metadata:
  name: $SUBSCRIPTION_NAME
  namespace: $OPERATOR_NAMESPACE
spec:
  channel: latest
  name: gitops-operator
  installPlanApproval: Automatic
  source: devel-gitops-service-source
  sourceNamespace: $CATALOG_NAMESPACE
EOF

    local out=''
    for i in $(seq 1 30); do
        echo >&2 "Waiting for operator to start... ($i)"
        out=$(kc get pods -n "$OPERATOR_NAMESPACE" --ignore-not-found --no-headers)
        echo "$out"
        if [[ "$out" =~ "Running" ]]; then
            echo >&2 "Operator is ready"
            return 0
        fi
        sleep 5
    done

    echo >&2 "Timeout waiting for operator to start. Current state:"
    echo >&2 "$out"
    kc events -n "$OPERATOR_NAMESPACE" >&2
    return 1
}

function main() {
    for tool in k3d kubectl; do
        if ! command -v "$tool" >/dev/null; then
            echo >&2 "$tool not found in PATH"
            exit 1
        fi
    done

    echo >&2 "Deploying version $VERSION to k3d cluster $K3D_CLUSTER"

    ensure_cluster
    ensure_olm
    ensure_monitoring_crds
    build_bundles
    install_catalog_source
    delete_operator
    install_operator
}

main "$@"
