#!/bin/bash

# The goal of this script is to run the Argo Rollouts operator tests from the argo-rollouts-manager repo against gitops-operator:
# - Runs the cluster-scoped/namespace-scoped E2E tests of the Argo Rollouts operator
# - Runs the upstream E2E tests from the argo-rollouts repo
# - Run the OpenShift Routes plugin tests
# OLM is the default. Set NON_OLM=true for a direct Deployment install.
# Set INTERACTIVE=true to choose whether to retry or skip a failed suite.
# Requires jq to read and update Rollouts environment settings.

set -exo pipefail

export OPERATOR_NAMESPACE=openshift-gitops-operator
readonly operator_deployment=openshift-gitops-operator-controller-manager
readonly cluster_test_namespaces=argo-rollouts,test-rom-ns-1,rom-ns-1,openshift-gitops-operator
readonly rollouts_env_names='["CLUSTER_SCOPED_ARGO_ROLLOUTS_NAMESPACES", "NAMESPACE_SCOPED_ARGO_ROLLOUTS"]'

function run_test_suite() {
  local suite="$1" status choice
  shift

  while true; do
    if "$@"; then
      return 0
    else
      status=$?
    fi

    if [[ "${INTERACTIVE:-false}" != true ]]; then
      return "$status"
    fi

    while true; do
      printf '%s failed (exit %s). [r]etry or [s]kip?\n' "$suite" "$status" >&2
      if ! read -r choice; then
        printf 'No response received. Exiting.\n' >&2
        return "$status"
      fi

      case "$choice" in
        r|R|retry) break ;;
        s|S|skip)
          printf 'Skipping %s.\n' "$suite" >&2
          return 0
          ;;
        *) printf 'Enter r to retry or s to skip.\n' >&2 ;;
      esac
    done
  done
}

function set_rollouts_env() {
  local desired_env="$1"

  if [[ -n "$operator_subscription" ]]; then
    # A merge patch replaces the env array, so retain the other Subscription entries.
    oc -n "$OPERATOR_NAMESPACE" get subscription "$operator_subscription" -o json |
      jq --argjson names "$rollouts_env_names" --argjson desired "$desired_env" '
        (.spec.config.env // [] | map(select(.name as $name | $names | index($name) == null))) + $desired as $env
        | {
            metadata: {resourceVersion: .metadata.resourceVersion},
            spec: {config: {env: (if $env == [] then null else $env end)}}
          }
      ' |
      oc -n "$OPERATOR_NAMESPACE" patch subscription "$operator_subscription" --type=merge --patch-file=/dev/stdin
  else
    local env_vars
    local -a env_args
    env_vars=$(jq -r --argjson names "$rollouts_env_names" '
      INDEX(.name) as $env
      | $names[]
      | if $env[.] then "\(.)=\($env[.].value)" else "\(.)-" end
    ' <<< "$desired_env") || return
    mapfile -t env_args <<< "$env_vars"
    oc -n "$OPERATOR_NAMESPACE" set env "deployment/$operator_deployment" "${env_args[@]}"
  fi
}

function wait_for_rollouts_env() {
  local scope="$1" desired_env="$2" attempt

  # OLM updates the Deployment asynchronously. Wait for the requested template
  # before waiting for the rollout, which could otherwise see the old replicas.
  for attempt in {1..30}; do
    if oc -n "$OPERATOR_NAMESPACE" get "deployment/$operator_deployment" -o json |
      jq -e --arg scope "$scope" --arg subscription "$operator_subscription" \
        --arg namespaces "$cluster_test_namespaces" --argjson names "$rollouts_env_names" \
        --argjson desired "$desired_env" '
        any(.spec.template.spec.containers[];
          .name == "manager" and (
            [.env[]? | select(.name as $name | $names | index($name) != null)]
            | if $scope == "cleanup" and $subscription != "" then
                # OLM can restore the default cluster namespace list from the CSV.
                all(.[]; .name != "NAMESPACE_SCOPED_ARGO_ROLLOUTS" and .value != $namespaces)
              else
                (map(.value //= "") | sort_by(.name)) == ($desired | sort_by(.name))
              end
          )
        )
      ' >/dev/null; then
      oc -n "$OPERATOR_NAMESPACE" rollout status "deployment/$operator_deployment" --timeout=5m
      return
    fi

    echo "Waiting for $scope Rollouts settings on deployment/$operator_deployment"
    sleep 5
  done

  echo "ERROR: Timed out waiting for $scope Rollouts settings on deployment/$operator_deployment" >&2
  return 1
}

function set_rollouts_scope() {
  local scope="$1" desired_env

  case "$scope" in
    cluster)
      desired_env='[{"name":"CLUSTER_SCOPED_ARGO_ROLLOUTS_NAMESPACES","value":"'"$cluster_test_namespaces"'"}]'
      ;;
    namespace)
      desired_env='[{"name":"NAMESPACE_SCOPED_ARGO_ROLLOUTS","value":"true"},{"name":"CLUSTER_SCOPED_ARGO_ROLLOUTS_NAMESPACES","value":""}]'
      ;;
    cleanup)
      desired_env='[]'
      ;;
  esac

  set_rollouts_env "$desired_env" || return
  wait_for_rollouts_env "$scope" "$desired_env"
}

operator_subscription=
if [[ "${OLM:-}" == true || -z "${NON_OLM:-}" ]]; then
  operator_subscription=openshift-gitops-operator
  if [[ -n "${CI:-}" ]]; then
    operator_subscription=$(oc -n "$OPERATOR_NAMESPACE" get subscriptions -o json |
      jq -er 'first(.items[].metadata.name | select(startswith("gitops-operator-")))')
  fi
fi

trap 'set_rollouts_scope cleanup' EXIT
set_rollouts_scope cluster

ROLLOUTS_TMP_DIR=$(mktemp -d)

cd $ROLLOUTS_TMP_DIR

git clone https://github.com/argoproj-labs/argo-rollouts-manager

cd "$ROLLOUTS_TMP_DIR/argo-rollouts-manager"

# This commit value will be automatically updated by calling 'hack/upgrade-rollouts-manager/go-run.sh':
# - It should always point to the same argo-rollouts-manager commit that is referenced in go.mod of gitops-operator (which will usually be the most recent argo-rollouts-manager commit)
TARGET_ROLLOUT_MANAGER_COMMIT=b9d5c7863c95df6d0e49d0fd7395db5c7d265a14

# This commit value will be automatically updated by calling 'hack/upgrade-rollouts-manager/go-run.sh':
# - It should always point to the same argo-rollouts-manager commit that is referenced in the version of argo-rollouts-manager that is in go.mod
TARGET_OPENSHIFT_ROUTE_ROLLOUT_PLUGIN_COMMIT=98c7fb9c86aa3d067fb4d1e87954c9560567d9e2

git checkout $TARGET_ROLLOUT_MANAGER_COMMIT

# 1) Run E2E tests from argo-rollouts-manager repo
# We use 'DISABLE_METRICS=true' since metrics gathering only works when run directly via Rollouts E2E tests

DISABLE_METRICS=true run_test_suite "Cluster-scoped Rollouts Manager E2E suite" make test-e2e-cluster-scoped

# Clean up old namespaces created by test
# NOTE: remove this once this is handled by 'make test-e2e' in argo-rollouts-manager repo
kubectl delete rolloutmanagers --all -n test-rom-ns-1 || true

set_rollouts_scope namespace

DISABLE_METRICS=true run_test_suite "Namespace-scoped Rollouts Manager E2E suite" make test-e2e-namespace-scoped

# Return to cluster scope before upstream setup creates its RolloutManager.
set_rollouts_scope cluster

# Clean up old namespaces created by test
# NOTE: remove this once this is handled by 'make test-e2e' in argo-rollouts-manager repo
kubectl delete rolloutmanagers --all -n test-rom-ns-1 || true

cd "$ROLLOUTS_TMP_DIR/argo-rollouts-manager"


# 2) Run E2E tests from argoproj/argo-rollouts repo

# Double the regex end anchors so GNU Make passes literal dollar signs to Go.
SKIP_RUN_STEP=true \
  E2E_TEST_OPTIONS='-skip="^TestFunctionalSuite$$/^(TestMalformedRollout|TestMalformedRolloutEphemeralCtr)$$"'"${E2E_TEST_OPTIONS:+ $E2E_TEST_OPTIONS}" \
  run_test_suite "Upstream Argo Rollouts E2E suite" hack/run-upstream-argo-rollouts-e2e-tests.sh

# December 2026: TestMalformedRollout and TestMalformedRolloutEphemeralCtr are causing the tests (that run after them) to fail. Re-evaluate at a later date.

# 3) Run rollouts-plugin-trafficrouter-openshift E2E tests

kubectl delete ns argo-rollouts || true

kubectl wait --timeout=5m --for=delete namespace/argo-rollouts

kubectl create ns argo-rollouts
kubectl config set-context --current --namespace=argo-rollouts

cat << EOF > "$ROLLOUTS_TMP_DIR/rollout-manager.yaml"
apiVersion: argoproj.io/v1alpha1
kind: RolloutManager
metadata:
  name: argo-rollout
  namespace: argo-rollouts
spec: {}
EOF

kubectl apply -f "$ROLLOUTS_TMP_DIR/rollout-manager.yaml"

cd "$ROLLOUTS_TMP_DIR"
git clone https://github.com/argoproj-labs/rollouts-plugin-trafficrouter-openshift

cd "$ROLLOUTS_TMP_DIR/rollouts-plugin-trafficrouter-openshift"

git checkout $TARGET_OPENSHIFT_ROUTE_ROLLOUT_PLUGIN_COMMIT

run_test_suite "OpenShift Routes plugin E2E suite" make test-e2e
