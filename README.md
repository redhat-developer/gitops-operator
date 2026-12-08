# OpenShift GitOps Operator

[![codecov](https://codecov.io/gh/redhat-developer/gitops-operator/graph/badge.svg?token=UXCZDD2JDI)](https://codecov.io/gh/redhat-developer/gitops-operator)
[![Documentation Status](https://app.readthedocs.org/projects/gitops-operator/badge/?version=latest)](https://app.readthedocs.org/projects/gitops-operator/builds/)

An operator that gets you an Argo CD for cluster configuration out-of-the-box on OpenShift along with the UI for visualizing environments.

# Getting started

## Making the operator available on the in-cluster OperatorHub

1. Add the following resource to your cluster:

```
apiVersion: operators.coreos.com/v1alpha1
kind: CatalogSource
metadata:
  name: devel-gitops-service-source
  namespace: openshift-marketplace
spec:
  displayName: "!!! GITOPS DEVEL !!!"
  image: quay.io/<QUAY_USERNAME>/gitops-operator-catalog:v<VERSION>
  publisher: "!!! GITOPS DEVEL !!!"
  sourceType: grpc
```
(Remember to replace the placeholders)

- This only works _after_ you have built and pushed the bundle and the catalog (see below).
- To verify the source is correctly configured, `oc y CatalogSource gitops-service-source -n openshift-marketplace | yq '.status.connectionState.lastObservedState'` should report `READY`.
  - If not, consult `oc get events -n openshift-marketplace`.

2. Go to the OperatorHub on OpenShift Webconsole and look for the "OpenShift GitOps" operator from `!!! GITOPS DEVEL !!!` source.

![a relative link](docs/assets/operatorhub-listing.png)

3. Install the operator in the `openshift-gitops-operator` namespace using the defaults in the wizard, and optionally, select the checkbox to enable cluster monitoring on the namespace. 
  Wait for it to show up in the list of "Installed Operators". 
  If it doesn't install properly, you can check on its status in the "Installed Operators" tab in the `openshift-gitops-operator` namespace, or `oc get jobs -n openshift-marketplace`.
  To rerun the operator install, make sure to remove the Subscription and the InstallPlan (if exists).

![a relative link](docs/assets/installed-operator.png)

4. To validate if the installation was successful, look for the route named `cluster` in the `openshift-gitops` namespace. Note: the namespace doesn't have to exist in advance, the operator creates it for you.

That's it! Your API `route` should be created for you. You don't need to explicitly create any operand/CR.

## Contributing


1. Clone the repository.
2. Login to a cluster on your command-line.
3. Execute `make install` to apply the CRDs.
4. Execute `make run` to run the operator locally.

## Tests

#### Unit tests

```
make test
```

#### e2e tests

```
make e2e-tests-ginkgo
```

#### Accessing redacted OpenShift CI logs

When the CI log file is deemed to contain information resembling passphrases or secret keys, the platform will make it unavailable with:

> This file contained potentially sensitive information and has been removed

To access the file and identify the offending piece of information, visit https://leaktk-gcs-filter-self-service-1043659492591.us-east1.run.app/self-service and paste there the raw log file URL to see the contents.

Remember to file a PR updating the test that is producing the undesired output identified by Tines, and redact it.

## Re-build and Deploy

This operator currently deploys the following payload:

```
quay.io/<quay-username>/gitops-backend:v0.0.1
```

If that's all that you are changing, the following steps are not needed in development
mode. You could update your image "payload" and re-install the operator.

Set the base image and version for building operator, bundle and index images.

```
export IMAGE=quay.io/<quay-username>/gitops-operator VERSION=1.8.0
```

Note quey.io will auto-create the repositories if they do not exist.
Make sure to change their visibility to public in Quay UI, so OpenShift can access them.  

1. Build and push the operator image.

```
make docker-build docker-push
```

2. Build and push the Bundle image (operator + OLM manifests)

```
make bundle
make bundle-build bundle-push
```

3. Build and push the Index image

```
make catalog-build catalog-push
```

The Index image powers the listing of the Operator on OperatorHub.

## Migrate from [Argo CD Community Operator](https://github.com/argoproj-labs/argocd-operator) to GitOps Operator

Please follow the [migration guide](https://gitops-operator.readthedocs.io/en/latest/install/migrate-from-argocd-operator/) when moving from the [Argo CD Community Operator](https://github.com/argoproj-labs/argocd-operator) to the GitOps Operator.

## Progressive Delivery

OpenShift GitOps from release v1.9.0 supports progressive delivery using [Argo Rollouts](https://argo-rollouts.readthedocs.io/en/stable/).

Users can enable progressive delivery by using a new type of CRD called `RolloutManager`. A detailed usage guide for this new CRD is available [here](https://argo-rollouts-manager.readthedocs.io/en/latest/crd_reference/).


