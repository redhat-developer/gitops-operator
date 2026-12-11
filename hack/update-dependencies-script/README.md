# update-dependencies-script

This is a simple go-based script that will upgrade the upstream dependencies in argocd-operator. At the moment it only supports Argo CD
and GitOps Promoter.

## To run this script:

In `(root)/Makefile`, modify `ARGO_CD_TARGET_VERSION` to target Argo CD version.

Example:
```
ARGO_CD_TARGET_VERSION ?= 3.1.8
```

Then run the script:
```
# Will update all components that have a script.
make update-dependencies

# Will just update Argo CD
make update-dependencies-argocd

# Will just update GitOps Promoter
make update-dependencies-gitops-promoter
```

See each dependency subdirectory's `main.go` for the list of files it updates.

## Environment overrides

- `GITOPS_PROMOTER_VERSION`: GitOps Promoter release from which CRDs are copied, image defaults are changed to, and
  is set in the `go.mod`. The release must match a tag in https://github.com/argoproj-labs/gitops-promoter.
- `REDIS_MIRROR_IMAGE`: image repository used to resolve the Redis digest. Defaults to
  `quay.io/akuity/redis`. If the digest cannot be resolved (for example, the mirror does not have
  the tag yet), the Redis digests are left unchanged and the rest of the update continues.
