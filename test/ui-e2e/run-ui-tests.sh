#!/bin/bash

# --project is the browser. --suite is which specs. other args go to playwright
ENV="local"
SUITE=""
HAS_PROJECT=false
HAS_SPEC=false
TEST_ARGS=()

while [[ "$#" -gt 0 ]]; do
    case $1 in
        --env=*) ENV="${1#*=}" ;;
        --suite=*)
            SUITE="${1#*=}"
            if [[ -z "$SUITE" ]]; then
                echo "Error: --suite needs argocd or monitoring."
                exit 1
            fi
            ;;
        --suite)
            if [[ -z "${2:-}" || "$2" == --* ]]; then
                echo "Error: --suite needs argocd or monitoring."
                exit 1
            fi
            SUITE="$2"
            shift
            ;;
        --project=*)
            HAS_PROJECT=true
            TEST_ARGS+=("$1")
            ;;
        --project)
            HAS_PROJECT=true
            TEST_ARGS+=("$1" "$2")
            shift
            ;;
        --trace|--reporter|--workers|--grep|--timeout|--retries)
            TEST_ARGS+=("$1")
            if [[ -n "${2:-}" && "$2" != --* ]]; then
                TEST_ARGS+=("$2")
                shift
            fi
            ;;
        *)
            if [[ "$1" != --* ]]; then
                HAS_SPEC=true
            fi
            TEST_ARGS+=("$1")
            ;;
    esac
    shift
done

case "$SUITE" in
    ""|argocd|monitoring) ;;
    *)
        echo "Error: unknown suite '$SUITE'. Use argocd or monitoring."
        exit 1
        ;;
esac

#making sure we are in the correct dir
cd "$(dirname "$0")" || exit 1

# Load environment variables based on mode
if [ "$ENV" = "ci" ] || [ "$ENV" = "pipeline" ]; then
    #ci/pipeline use only exported variables from the environment
    echo "Running in CI/pipeline mode - using exported environment variables..."
    #warn if private repo credentials are missing
    if [ -z "$PRIVATE_REPO_URL" ]; then
        echo "Warning: PRIVATE_REPO_URL not set - private repo tests may be skipped"
    fi
else
    #local try .env first then fall back to exported variables
    if [ -f .env ]; then
        echo "Loading variables from .env file..."
        set -a  #export all variables
        source .env
        set +a  #stop auto export
    else
        echo "No .env file found, using shell-exported variables..."
    fi
fi

#username (might be something different for rosa - can be overwritten with export CLUSTER_USER)
export CLUSTER_USER=${CLUSTER_USER:-"kubeadmin"}
export IDP=${IDP:-"kube:admin"}

#check auth state first
echo "Syncing CLI context..."
if [ -n "$OC_API_URL" ] && [ -n "$CLUSTER_PASSWORD" ]; then
    # If variables exist, FORCE the CLI to match them so there is no cross-cluster confusion
    echo "Logging into $OC_API_URL..."
    oc login "$OC_API_URL" -u "$CLUSTER_USER" -p "$CLUSTER_PASSWORD" --insecure-skip-tls-verify=true > /dev/null 2>&1
    
    if [ $? -ne 0 ]; then
        echo "Error: Failed to log into the cluster. Please check the credentials in your .env file."
        exit 1
    fi
elif ! oc whoami > /dev/null 2>&1; then
    #if variables don't exist AND we aren't logged in fail out
    echo "Error: Not logged in. Missing OC_API_URL or CLUSTER_PASSWORD."
    exit 1
else
    #if variables don't exist but we ARE logged in locally just use the current session
    echo "No .env credentials found. Using existing oc CLI session..."
fi

#find the URLs for console and argocd 
echo "Discovering component URLs..."
export ARGOCD_URL=$(oc get route openshift-gitops-server -n openshift-gitops -o jsonpath='{"https://"}{.spec.host}')
export CONSOLE_URL=$(oc whoami --show-console)

if [ -z "$ARGOCD_URL" ] || [ -z "$CONSOLE_URL" ]; then
    echo "Error: Could not find Argo CD or Console routes."
    exit 1
fi

echo "OpenShift Console: $CONSOLE_URL"
echo " Argo CD UI:        $ARGOCD_URL"

#clean up any old Playwright state
echo "Getting rid of any old browser sessions..."
rm -f .auth/storageState.json || true 

#run Playwright 
echo " Starting Playwright tests..."

echo " "
#get the installed gitops  version 
GITOPS_VERSION=$(oc get csv -n openshift-gitops -o jsonpath='{.items[?(@.spec.displayName=="Red Hat OpenShift GitOps")].spec.version}' 2>/dev/null)
if [ -z "$GITOPS_VERSION" ]; then
    GITOPS_VERSION="Unknown"
fi

#get Argo CD version
ARGO_API_VERSION=$(curl -s -k --max-time 10 "$ARGOCD_URL/api/version" | grep -o '"Version":"[^"]*"' | cut -d'"' -f4)
if [ -z "$ARGO_API_VERSION" ]; then
    ARGO_API_VERSION="Unknown"
fi

echo " TARGETING GITOPS VERSION:  v$GITOPS_VERSION"
echo " TARGETING ARGO CD VERSION: $ARGO_API_VERSION"
echo " "

#chrome unless a browser was named. firefox only when --project=firefox is passed
if [[ "$HAS_PROJECT" != true ]]; then
    TEST_ARGS+=(--project=chromium)
fi

#spec file wins over the suite folder
SUITE_ARGS=()
if [[ -n "$SUITE" && "$HAS_SPEC" != true ]]; then
    case "$SUITE" in
        monitoring)
            SUITE_ARGS+=(tests/monitoring)
            ;;
        argocd)
            SUITE_ARGS+=(tests/argocd)
            ;;
    esac
    echo "Suite: $SUITE"
fi

# 2. Execute based on the environment
if [ "$ENV" = "ci" ] || [ "$ENV" = "pipeline" ]; then
    echo "Running headlessly in automation ($ENV)..."
    
    #hard-fails
    npm ci || { echo "Error: npm ci failed."; exit 1; }
    
    if [ "$(uname -s)" = "Darwin" ]; then
        npx playwright install chromium || { echo "Error: Playwright browser install failed."; exit 1; }
    else
        npx playwright install chromium --with-deps || { echo "Error: Playwright browser install failed."; exit 1; }
    fi
    
    #headed from args
    FILTERED_ARGS=()
    for arg in "${TEST_ARGS[@]}"; do
        if [[ "$arg" != "--headed" ]]; then
            FILTERED_ARGS+=("$arg")
        fi
    done
    
    npx playwright test "${FILTERED_ARGS[@]}" "${SUITE_ARGS[@]}" --reporter=list
    
else
    echo "Running Locally..."
    npx playwright test "${TEST_ARGS[@]}" "${SUITE_ARGS[@]}"
fi