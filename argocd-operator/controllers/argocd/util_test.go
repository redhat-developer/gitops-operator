package argocd

import (
	"context"
	b64 "encoding/base64"
	"fmt"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	logf "sigs.k8s.io/controller-runtime/pkg/log"

	argoproj "github.com/redhat-developer/gitops-operator/argocd-operator/api/v1beta1"
	"github.com/redhat-developer/gitops-operator/argocd-operator/common"
	"github.com/redhat-developer/gitops-operator/argocd-operator/controllers/argoutil"

	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	testclient "k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"
)

const (
	dexTestImage              = "testing/dex:latest"
	argoTestImage             = "testing/argocd:latest"
	argoTestImageOtherVersion = "testing/argocd:test"
	redisTestImage            = "testing/redis:latest"
	redisHATestImage          = "testing/redis:latest-ha"
	redisHAProxyTestImage     = "testing/redis-ha-haproxy:latest-ha"
)

func parallelismLimit(n int32) argoCDOpt {
	return func(a *argoproj.ArgoCD) {
		a.Spec.Controller.ParallelismLimit = n
	}
}

func logFormat(f string) argoCDOpt {
	return func(a *argoproj.ArgoCD) {
		a.Spec.Controller.LogFormat = f
	}
}

func logLevel(l string) argoCDOpt {
	return func(a *argoproj.ArgoCD) {
		a.Spec.Controller.LogLevel = l
	}
}

func extraCommandArgs(l []string) argoCDOpt {
	return func(a *argoproj.ArgoCD) {
		a.Spec.Controller.ExtraCommandArgs = l
	}
}

func appSync(s int) argoCDOpt {
	return func(a *argoproj.ArgoCD) {
		a.Spec.Controller.AppSync = &metav1.Duration{Duration: time.Second * time.Duration(s)}
	}
}

var imageTests = []struct {
	name      string
	pre       func(t *testing.T)
	opts      []argoCDOpt
	want      string
	imageFunc func(a *argoproj.ArgoCD) string
}{
	{
		name:      "dex default configuration",
		imageFunc: getDexContainerImage,
		want:      argoutil.CombineImageTag(common.ArgoCDDefaultDexImage, common.ArgoCDDefaultDexVersion),
	},
	{
		name:      "dex spec configuration",
		imageFunc: getDexContainerImage,
		want:      dexTestImage,
		opts: []argoCDOpt{func(a *argoproj.ArgoCD) {
			a.Spec.SSO = &argoproj.ArgoCDSSOSpec{
				Provider: argoproj.SSOProviderTypeDex,
				Dex: &argoproj.ArgoCDDexSpec{
					Image:   "testing/dex",
					Version: "latest",
				},
			}
		}},
	},
	{
		name:      "dex env configuration",
		imageFunc: getDexContainerImage,
		want:      dexTestImage,
		pre: func(t *testing.T) {
			t.Setenv(common.ArgoCDDexImageEnvName, dexTestImage)
		},
	},
	{
		name:      "argo default configuration",
		imageFunc: getArgoContainerImage,
		want:      argoutil.CombineImageTag(common.ArgoCDDefaultArgoImage, common.ArgoCDDefaultArgoVersion),
	},
	{
		name:      "argo spec configuration",
		imageFunc: getArgoContainerImage,
		want:      argoTestImage, opts: []argoCDOpt{func(a *argoproj.ArgoCD) {
			a.Spec.Image = "testing/argocd"
			a.Spec.Version = "latest"
		}},
	},
	{
		name:      "argo env configuration",
		imageFunc: getArgoContainerImage,
		want:      argoTestImage,
		pre: func(t *testing.T) {
			t.Setenv(common.ArgoCDImageEnvName, argoTestImage)
		},
	},
	{
		name:      "repo default configuration",
		imageFunc: getRepoServerContainerImage,
		want:      argoutil.CombineImageTag(common.ArgoCDDefaultArgoImage, common.ArgoCDDefaultArgoVersion),
	},
	{
		name:      "repo spec configuration",
		imageFunc: getRepoServerContainerImage,
		want:      argoTestImage, opts: []argoCDOpt{func(a *argoproj.ArgoCD) {
			a.Spec.Repo.Image = "testing/argocd"
			a.Spec.Repo.Version = "latest"
		}},
	},
	{
		name:      "repo configuration fallback spec",
		imageFunc: getRepoServerContainerImage,
		want:      argoTestImageOtherVersion, opts: []argoCDOpt{func(a *argoproj.ArgoCD) {
			a.Spec.Image = "testing/argocd"
			a.Spec.Version = "test"
		}},
	},
	{
		name:      "argo env configuration",
		imageFunc: getRepoServerContainerImage,
		want:      argoTestImage,
		pre: func(t *testing.T) {
			t.Setenv(common.ArgoCDImageEnvName, argoTestImage)
		},
	},
	{
		name:      "redis default configuration",
		imageFunc: argoutil.GetRedisContainerImage,
		want:      argoutil.CombineImageTag(common.ArgoCDDefaultRedisImage, common.ArgoCDDefaultRedisVersion),
	},
	{
		name:      "redis spec configuration",
		imageFunc: argoutil.GetRedisContainerImage,
		want:      redisTestImage,
		opts: []argoCDOpt{func(a *argoproj.ArgoCD) {
			a.Spec.Redis.Image = "testing/redis"
			a.Spec.Redis.Version = "latest"
		}},
	},
	{
		name:      "redis env configuration",
		imageFunc: argoutil.GetRedisContainerImage,
		want:      redisTestImage,
		pre: func(t *testing.T) {
			t.Setenv(common.ArgoCDRedisImageEnvName, redisTestImage)
		},
	},
	{
		name:      "redis ha default configuration",
		imageFunc: argoutil.GetRedisHAContainerImage,
		want: argoutil.CombineImageTag(
			common.ArgoCDDefaultRedisImage,
			common.ArgoCDDefaultRedisVersionHA),
	},
	{
		name:      "redis ha spec configuration",
		imageFunc: argoutil.GetRedisHAContainerImage,
		want:      redisHATestImage,
		opts: []argoCDOpt{func(a *argoproj.ArgoCD) {
			a.Spec.Redis.Image = "testing/redis"
			a.Spec.Redis.Version = "latest-ha"
		}},
	},
	{
		name:      "redis ha env configuration",
		imageFunc: argoutil.GetRedisHAContainerImage,
		want:      redisHATestImage,
		pre: func(t *testing.T) {
			t.Setenv(common.ArgoCDRedisHAImageEnvName, redisHATestImage)
		},
	},
	{
		name:      "redis ha proxy default configuration",
		imageFunc: argoutil.GetRedisHAProxyContainerImage,
		want: argoutil.CombineImageTag(
			common.ArgoCDDefaultRedisHAProxyImage,
			common.ArgoCDDefaultRedisHAProxyVersion),
	},
	{
		name:      "redis ha proxy spec configuration",
		imageFunc: argoutil.GetRedisHAProxyContainerImage,
		want:      redisHAProxyTestImage,
		opts: []argoCDOpt{func(a *argoproj.ArgoCD) {
			a.Spec.HA.RedisProxyImage = "testing/redis-ha-haproxy"
			a.Spec.HA.RedisProxyVersion = "latest-ha"
		}},
	},
	{
		name:      "redis ha proxy env configuration",
		imageFunc: argoutil.GetRedisHAProxyContainerImage,
		want:      redisHAProxyTestImage,
		pre: func(t *testing.T) {
			t.Setenv(common.ArgoCDRedisHAProxyImageEnvName, redisHAProxyTestImage)
		},
	},
}

func TestContainerImages_configuration(t *testing.T) {
	for _, tt := range imageTests {
		t.Run(tt.name, func(rt *testing.T) {
			if tt.pre != nil {
				tt.pre(rt)
			}
			a := makeTestArgoCD(tt.opts...)
			image := tt.imageFunc(a)
			if image != tt.want {
				rt.Errorf("got %q, want %q", image, tt.want)
			}
		})
	}
}

var argoServerURITests = []struct {
	name         string
	routeEnabled bool
	opts         []argoCDOpt
	want         string
}{
	{
		name:         "test with no host name - default",
		routeEnabled: false,
		want:         "https://argocd-server",
	},
	{
		name:         "test with external host name",
		routeEnabled: false,
		opts: []argoCDOpt{func(a *argoproj.ArgoCD) {
			a.Spec.Server.Host = "test-host-name"
		}},
		want: "https://test-host-name",
	},
}

func setRouteAPIFound(t *testing.T, routeEnabled bool) {
	routeAPIEnabledTemp := argoutil.IsRouteAPIAvailable()
	t.Cleanup(func() {
		argoutil.SetRouteAPIFound(routeAPIEnabledTemp)
	})
	argoutil.SetRouteAPIFound(routeEnabled)
}

func TestGetArgoServerURI(t *testing.T) {
	for _, tt := range argoServerURITests {
		t.Run(tt.name, func(t *testing.T) {
			cr := makeTestArgoCD(tt.opts...)
			r := &ReconcileArgoCD{}
			setRouteAPIFound(t, tt.routeEnabled)
			result, err := r.getArgoServerURI(cr)
			assert.Nil(t, err)
			if result != tt.want {
				t.Errorf("%s test failed, got=%q want=%q", tt.name, result, tt.want)
			}
		})
	}
}

func TestRemoveDeletionFinalizer(t *testing.T) {
	t.Run("ArgoCD resource present", func(t *testing.T) {
		a := makeTestArgoCD(addFinalizer(common.ArgoCDDeletionFinalizer))

		resObjs := []client.Object{a}
		subresObjs := []client.Object{a}
		runtimeObjs := []runtime.Object{}
		sch := makeTestReconcilerScheme(argoproj.AddToScheme)
		cl := makeTestReconcilerClient(sch, resObjs, subresObjs, runtimeObjs)
		r := makeTestReconciler(cl, sch, testclient.NewSimpleClientset())

		err := r.removeDeletionFinalizer(a)
		assert.NoError(t, err)
		if a.IsDeletionFinalizerPresent() {
			t.Fatal("Expected deletion finalizer to be removed")
		}
	})
	t.Run("ArgoCD resource absent", func(t *testing.T) {
		a := makeTestArgoCD(addFinalizer(common.ArgoCDDeletionFinalizer))

		resObjs := []client.Object{}
		subresObjs := []client.Object{}
		runtimeObjs := []runtime.Object{}
		sch := makeTestReconcilerScheme(argoproj.AddToScheme)
		cl := makeTestReconcilerClient(sch, resObjs, subresObjs, runtimeObjs)
		r := makeTestReconciler(cl, sch, testclient.NewSimpleClientset())

		err := r.removeDeletionFinalizer(a)
		assert.Error(t, err, `failed to remove deletion finalizer from argocd: argocds.argoproj.io "argocd" not found`)
	})
}

func TestAddDeletionFinalizer(t *testing.T) {
	t.Run("ArgoCD resource present", func(t *testing.T) {
		a := makeTestArgoCD()

		resObjs := []client.Object{a}
		subresObjs := []client.Object{a}
		runtimeObjs := []runtime.Object{}
		sch := makeTestReconcilerScheme(argoproj.AddToScheme)
		cl := makeTestReconcilerClient(sch, resObjs, subresObjs, runtimeObjs)
		r := makeTestReconciler(cl, sch, testclient.NewSimpleClientset())

		err := r.addDeletionFinalizer(a)
		assert.NoError(t, err)
		if !a.IsDeletionFinalizerPresent() {
			t.Fatal("Expected deletion finalizer to be added")
		}
	})
	t.Run("ArgoCD resource absent", func(t *testing.T) {
		a := makeTestArgoCD()

		resObjs := []client.Object{}
		subresObjs := []client.Object{}
		runtimeObjs := []runtime.Object{}
		sch := makeTestReconcilerScheme(argoproj.AddToScheme)
		cl := makeTestReconcilerClient(sch, resObjs, subresObjs, runtimeObjs)
		r := makeTestReconciler(cl, sch, testclient.NewSimpleClientset())

		err := r.addDeletionFinalizer(a)
		assert.Error(t, err, `failed to add deletion finalizer for argocd: argocds.argoproj.io "argocd" not found`)
	})
}

func TestArgoCDInstanceSelector(t *testing.T) {
	t.Run("Selector for a Valid name", func(t *testing.T) {
		validName := "argocd-server"
		selector, err := argocdInstanceSelector(validName)
		assert.NoError(t, err)
		assert.Equal(t, selector.String(), "app.kubernetes.io/managed-by=argocd-server")
	})
	t.Run("Selector for an Invalid name", func(t *testing.T) {
		invalidName := "argocd-*/"
		selector, err := argocdInstanceSelector(invalidName)
		// assert.ErrorContains(t, err, `failed to create a requirement for values[0][app.kubernetes.io/managed-by]: Invalid value: "argocd-*/`)
		// TODO: https://github.com/stretchr/testify/pull/1022 introduced ErrorContains, but is not yet available in a tagged release. Revert to ErrorContains once this becomes available
		assert.Error(t, err)
		assert.Contains(t, err.Error(), `failed to create a requirement for values[0][app.kubernetes.io/managed-by]: Invalid value: "argocd-*/`)

		assert.Equal(t, selector, nil)
	})
}

func TestGetArgoApplicationControllerCommand(t *testing.T) {
	defaultResult := []string{
		"argocd-application-controller",
		"--operation-processors",
		"10",
		"--redis",
		"argocd-redis.argocd.svc.cluster.local.:6379",
		"--repo-server",
		"argocd-repo-server.argocd.svc.cluster.local.:8081",
		"--status-processors",
		"20",
		"--kubectl-parallelism-limit",
		"10",
		"--loglevel",
		"info",
		"--logformat",
		"text",
		"--persist-resource-health",
	}

	controllerProcessorsChangedResult := func(n string) []string {
		return []string{
			"argocd-application-controller",
			"--operation-processors",
			"10",
			"--redis",
			"argocd-redis.argocd.svc.cluster.local.:6379",
			"--repo-server",
			"argocd-repo-server.argocd.svc.cluster.local.:8081",
			"--status-processors",
			n,
			"--kubectl-parallelism-limit",
			"10",
			"--loglevel",
			"info",
			"--logformat",
			"text",
			"--persist-resource-health",
		}
	}

	operationProcessorsChangedResult := func(n string) []string {
		return []string{
			"argocd-application-controller",
			"--operation-processors",
			n,
			"--redis",
			"argocd-redis.argocd.svc.cluster.local.:6379",
			"--repo-server",
			"argocd-repo-server.argocd.svc.cluster.local.:8081",
			"--status-processors",
			"20",
			"--kubectl-parallelism-limit",
			"10",
			"--loglevel",
			"info",
			"--logformat",
			"text",
			"--persist-resource-health",
		}
	}

	operationProcessorsChangedResult2 := func(n string) []string {
		return []string{
			"argocd-application-controller",
			"--redis",
			"argocd-redis.argocd.svc.cluster.local.:6379",
			"--repo-server",
			"argocd-repo-server.argocd.svc.cluster.local.:8081",
			"--status-processors",
			"20",
			"--kubectl-parallelism-limit",
			"10",
			"--loglevel",
			"info",
			"--logformat",
			"text",
			"--persist-resource-health",
			"--operation-processors",
			n,
		}
	}

	parallelismLimitChangedResult := func(n string) []string {
		return []string{
			"argocd-application-controller",
			"--operation-processors",
			"10",
			"--redis",
			"argocd-redis.argocd.svc.cluster.local.:6379",
			"--repo-server",
			"argocd-repo-server.argocd.svc.cluster.local.:8081",
			"--status-processors",
			"20",
			"--kubectl-parallelism-limit",
			n,
			"--loglevel",
			"info",
			"--logformat",
			"text",
			"--persist-resource-health",
		}
	}

	logFormatChangedResult := func(f string) []string {
		return []string{
			"argocd-application-controller",
			"--operation-processors",
			"10",
			"--redis",
			"argocd-redis.argocd.svc.cluster.local.:6379",
			"--repo-server",
			"argocd-repo-server.argocd.svc.cluster.local.:8081",
			"--status-processors",
			"20",
			"--kubectl-parallelism-limit",
			"10",
			"--loglevel",
			"info",
			"--logformat",
			f,
			"--persist-resource-health",
		}
	}

	logLevelChangedResult := func(l string) []string {
		return []string{
			"argocd-application-controller",
			"--operation-processors",
			"10",
			"--redis",
			"argocd-redis.argocd.svc.cluster.local.:6379",
			"--repo-server",
			"argocd-repo-server.argocd.svc.cluster.local.:8081",
			"--status-processors",
			"20",
			"--kubectl-parallelism-limit",
			"10",
			"--loglevel",
			l,
			"--logformat",
			"text",
			"--persist-resource-health",
		}
	}

	extraCommandArgsChangedResult := func(l []string) []string {
		return append(defaultResult, l...)
	}

	cmdTests := []struct {
		name string
		opts []argoCDOpt
		want []string
	}{
		{
			"defaults",
			[]argoCDOpt{},
			defaultResult,
		},
		{
			"configured status processors",
			[]argoCDOpt{controllerProcessors(30)},
			controllerProcessorsChangedResult("30"),
		},
		{
			"configured status processors to zero",
			[]argoCDOpt{controllerProcessors(0)},
			defaultResult,
		},
		{
			"configured status processors to be between zero and default",
			[]argoCDOpt{controllerProcessors(10)},
			controllerProcessorsChangedResult("10"),
		},
		{
			"configured operation processors",
			[]argoCDOpt{operationProcessors(15)},
			operationProcessorsChangedResult("15"),
		},
		{
			"configured operation processors to zero",
			[]argoCDOpt{operationProcessors(0)},
			defaultResult,
		},
		{
			"configured operation processors to be between zero and ten",
			[]argoCDOpt{operationProcessors(5)},
			operationProcessorsChangedResult("5"),
		},
		{
			"configured parallelism limit",
			[]argoCDOpt{parallelismLimit(30)},
			parallelismLimitChangedResult("30"),
		},
		{
			"configured parallelism limit to zero",
			[]argoCDOpt{parallelismLimit(0)},
			defaultResult,
		},
		{
			"configured invalid logformat",
			[]argoCDOpt{logFormat("arbitrary")},
			defaultResult,
		},
		{
			"configured json logformat",
			[]argoCDOpt{logFormat("json")},
			logFormatChangedResult("json"),
		},
		{
			"configured text logformat",
			[]argoCDOpt{logFormat("text")},
			logFormatChangedResult("text"),
		},
		{
			"configured invalid loglevel",
			[]argoCDOpt{logLevel("arbitrary")},
			defaultResult,
		},
		{
			"configured debug loglevel",
			[]argoCDOpt{logLevel("debug")},
			logLevelChangedResult("debug"),
		},
		{
			"configured info loglevel",
			[]argoCDOpt{logLevel("info")},
			logLevelChangedResult("info"),
		},
		{
			"configured warn loglevel",
			[]argoCDOpt{logLevel("warn")},
			logLevelChangedResult("warn"),
		},
		{
			"configured error loglevel",
			[]argoCDOpt{logLevel("error")},
			logLevelChangedResult("error"),
		},
		{
			"configured extraCommandArgs",
			[]argoCDOpt{extraCommandArgs([]string{"--hydrator-enabled"})},
			extraCommandArgsChangedResult([]string{"--hydrator-enabled"}),
		},
		{
			"overriding default argument using extraCommandArgs",
			[]argoCDOpt{extraCommandArgs([]string{"--operation-processors", "15"})},
			operationProcessorsChangedResult2("15"),
		},
		{
			"configured empty extraCommandArgs",
			[]argoCDOpt{extraCommandArgs([]string{})},
			defaultResult,
		},
		{
			"configured extraCommandArgs with duplicate values",
			[]argoCDOpt{extraCommandArgs([]string{"--status-processors", "20"})},
			defaultResult,
		},
	}

	for _, tt := range cmdTests {
		cr := makeTestArgoCD(tt.opts...)
		cmd := getArgoApplicationControllerCommand(cr, false)

		if !reflect.DeepEqual(cmd, tt.want) {
			t.Fatalf("got %#v, want %#v", cmd, tt.want)
		}
	}
}

func TestGetArgoApplicationContainerEnv(t *testing.T) {
	sync60s := []corev1.EnvVar{
		{Name: "HOME", Value: "/home/argocd", ValueFrom: (*corev1.EnvVarSource)(nil)},
		{Name: "ARGOCD_RECONCILIATION_TIMEOUT", Value: "60s", ValueFrom: (*corev1.EnvVarSource)(nil)},
		{Name: "ARGOCD_APPLICATION_CONTROLLER_PERSIST_RESOURCE_HEALTH", ValueFrom: &corev1.EnvVarSource{
			ConfigMapKeyRef: &corev1.ConfigMapKeySelector{
				LocalObjectReference: corev1.LocalObjectReference{Name: common.ArgoCDCmdParamsConfigMapName},
				Key:                  "controller.resource.health.persist",
			},
		}},
	}

	cmdTests := []struct {
		name string
		opts []argoCDOpt
		want []corev1.EnvVar
	}{
		{
			"configured apsync to 60s",
			[]argoCDOpt{appSync(60)},
			sync60s,
		},
	}

	for _, tt := range cmdTests {
		cr := makeTestArgoCD(tt.opts...)
		env := getArgoControllerContainerEnv(cr, 1)

		if !reflect.DeepEqual(env, tt.want) {
			t.Fatalf("got %#v, want %#v", env, tt.want)
		}
	}
}

func controllerMemLimit() argoCDOpt {
	return func(a *argoproj.ArgoCD) {
		if a.Spec.Controller.Resources == nil {
			a.Spec.Controller.Resources = &corev1.ResourceRequirements{}
		}
		if a.Spec.Controller.Resources.Limits == nil {
			a.Spec.Controller.Resources.Limits = corev1.ResourceList{}
		}
		a.Spec.Controller.Resources.Limits[corev1.ResourceMemory] = resource.MustParse("2000Mi")
	}
}

func controllerGoRuntimeEnabled(enabled bool) argoCDOpt {
	return func(a *argoproj.ArgoCD) {
		if a.Spec.Controller.GoRuntime == nil {
			a.Spec.Controller.GoRuntime = &argoproj.ArgoCDGoRuntimeSpec{}
		}
		a.Spec.Controller.GoRuntime.Enabled = &enabled
	}
}

func controllerGoRuntimeMemLimitPercent(percent int32) argoCDOpt {
	return func(a *argoproj.ArgoCD) {
		if a.Spec.Controller.GoRuntime == nil {
			a.Spec.Controller.GoRuntime = &argoproj.ArgoCDGoRuntimeSpec{}
		}
		a.Spec.Controller.GoRuntime.MemoryLimitPercent = &percent
	}
}

func controllerCPULimit(cpuLimit string) argoCDOpt {
	return func(a *argoproj.ArgoCD) {
		if a.Spec.Controller.Resources == nil {
			a.Spec.Controller.Resources = &corev1.ResourceRequirements{}
		}
		if a.Spec.Controller.Resources.Limits == nil {
			a.Spec.Controller.Resources.Limits = corev1.ResourceList{}
		}
		a.Spec.Controller.Resources.Limits[corev1.ResourceCPU] = resource.MustParse(cpuLimit)
	}
}

func TestGetArgoApplicationControllerGoRuntimeEnv(t *testing.T) {
	tests := []struct {
		name        string
		opts        []argoCDOpt
		envVarValue string // value of common.DisableGoRuntimeTuning to set for the test, "" to unset
		want        []corev1.EnvVar
	}{
		{
			name: "no memory limit configured: no GOMEMLIMIT is set, even though feature is enabled by default",
			opts: nil,
			want: []corev1.EnvVar{},
		},
		{
			name: "memory limit configured: GOMEMLIMIT is derived as a percentage of the memory limit",
			opts: []argoCDOpt{controllerMemLimit()},
			want: []corev1.EnvVar{
				{Name: "GOMEMLIMIT", Value: "1677721600"}, // 2000Mi * 80 / 100, in bytes
			},
		},
		{
			name:        "feature disabled via operator kill switch (DISABLE_GO_RUNTIME_TUNING=true): no GOMEMLIMIT is set, even with a memory limit configured",
			opts:        []argoCDOpt{controllerMemLimit()},
			envVarValue: "true",
			want:        []corev1.EnvVar{},
		},
		{
			name:        "kill switch explicitly set to false: behaves the same as default-on",
			opts:        []argoCDOpt{controllerMemLimit()},
			envVarValue: "false",
			want: []corev1.EnvVar{
				{Name: "GOMEMLIMIT", Value: "1677721600"},
			},
		},
		{
			name:        "kill switch set to a non-'true' value: behaves the same as default-on",
			opts:        []argoCDOpt{controllerMemLimit()},
			envVarValue: "yes-but-not-exactly-true",
			want: []corev1.EnvVar{
				{Name: "GOMEMLIMIT", Value: "1677721600"},
			},
		},
		{
			name: "per-instance opt-out via .spec.controller.goRuntime.enabled=false: no GOMEMLIMIT is set, even though the operator-level default is on",
			opts: []argoCDOpt{controllerMemLimit(), controllerGoRuntimeEnabled(false)},
			want: []corev1.EnvVar{},
		},
		{
			name: "per-instance .spec.controller.goRuntime.enabled=true is a no-op when the operator-level default is already on",
			opts: []argoCDOpt{controllerMemLimit(), controllerGoRuntimeEnabled(true)},
			want: []corev1.EnvVar{
				{Name: "GOMEMLIMIT", Value: "1677721600"},
			},
		},
		{
			name:        "per-instance .spec.controller.goRuntime.enabled=true cannot override the operator-level kill switch",
			opts:        []argoCDOpt{controllerMemLimit(), controllerGoRuntimeEnabled(true)},
			envVarValue: "true",
			want:        []corev1.EnvVar{},
		},
		{
			name: "per-instance .spec.controller.goRuntime.memoryLimitPercent overrides the default 80% headroom",
			opts: []argoCDOpt{controllerMemLimit(), controllerGoRuntimeMemLimitPercent(50)},
			want: []corev1.EnvVar{
				{Name: "GOMEMLIMIT", Value: "1048576000"}, // 2000Mi * 50 / 100, in bytes
			},
		},
		{
			name: "no CPU limit configured: no GOMAXPROCS is set, even though feature is enabled by default",
			opts: nil,
			want: []corev1.EnvVar{},
		},
		{
			name: "CPU limit configured: GOMAXPROCS is derived from the CPU limit (full cores)",
			opts: []argoCDOpt{controllerCPULimit("2000m")},
			want: []corev1.EnvVar{
				{Name: "GOMAXPROCS", Value: "2"}, // 2000m = 2 cores, 100% of 2 = 2
			},
		},
		{
			name: "sub-core CPU limit: GOMAXPROCS floors at 1, never 0",
			opts: []argoCDOpt{controllerCPULimit("250m")},
			want: []corev1.EnvVar{
				{Name: "GOMAXPROCS", Value: "1"}, // 250m = 0.25 cores, floor(0.25) = 0, raised to the minimum of 1
			},
		},
		{
			name: "fractional CPU limit: GOMAXPROCS correctly computed",
			opts: []argoCDOpt{controllerCPULimit("1500m")},
			want: []corev1.EnvVar{
				{Name: "GOMAXPROCS", Value: "1"}, // 1500m / 1000 = 1.5, truncated to 1
			},
		},
		{
			name: "both memory and CPU limits configured: both GOMEMLIMIT and GOMAXPROCS are set",
			opts: []argoCDOpt{controllerMemLimit(), controllerCPULimit("2000m")},
			want: []corev1.EnvVar{
				{Name: "GOMEMLIMIT", Value: "1677721600"}, // 2000Mi * 80 / 100
				{Name: "GOMAXPROCS", Value: "2"},          // 2000m / 1000 = 2.0
			},
		},
		{
			name: "both memory and CPU limits, but GoRuntime disabled: no env vars are set",
			opts: []argoCDOpt{controllerMemLimit(), controllerCPULimit("2000m"), controllerGoRuntimeEnabled(false)},
			want: []corev1.EnvVar{},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.envVarValue != "" {
				os.Setenv(common.DisableGoRuntimeTuning, tt.envVarValue)
				defer os.Unsetenv(common.DisableGoRuntimeTuning)
			}

			cr := makeTestArgoCD(tt.opts...)
			env := getArgoApplicationControllerGoRuntimeEnv(cr)

			if !reflect.DeepEqual(env, tt.want) {
				t.Fatalf("got %#v, want %#v", env, tt.want)
			}
		})
	}
}

func TestDeleteRBACsForNamespace(t *testing.T) {
	a := makeTestArgoCD()
	testClient := testclient.NewSimpleClientset()
	testNameSpace := "testNameSpace"

	role := newRole("xyz", policyRuleForApplicationController(), a)
	role.Namespace = testNameSpace

	// create role with label
	_, err := testClient.RbacV1().Roles(testNameSpace).Create(context.TODO(), role, metav1.CreateOptions{})
	assert.NoError(t, err)

	role2 := newRole("abc", policyRuleForApplicationController(), a)
	role2.Namespace = testNameSpace
	role2.Labels = map[string]string{}

	// create role without label
	_, err = testClient.RbacV1().Roles(testNameSpace).Create(context.TODO(), role2, metav1.CreateOptions{})
	assert.NoError(t, err)

	roleBinding := newRoleBindingWithname("xyz", a)
	roleBinding.Namespace = testNameSpace

	// create roleBinding with label
	_, err = testClient.RbacV1().RoleBindings(testNameSpace).Create(context.TODO(), roleBinding, metav1.CreateOptions{})
	assert.NoError(t, err)

	roleBinding2 := newRoleBindingWithname("abc", a)
	roleBinding2.Namespace = testNameSpace
	roleBinding2.Labels = map[string]string{}

	// create RoleBinding without label
	_, err = testClient.RbacV1().RoleBindings(testNameSpace).Create(context.TODO(), roleBinding2, metav1.CreateOptions{})
	assert.NoError(t, err)

	// run deleteRBACsForNamespace
	assert.NoError(t, deleteRBACsForNamespace(testNameSpace, testClient, a))

	// role with the label should be deleted
	_, err = testClient.RbacV1().Roles(testNameSpace).Get(context.TODO(), role.Name, metav1.GetOptions{})
	// assert.ErrorContains(t, err, "not found")
	// TODO: https://github.com/stretchr/testify/pull/1022 introduced ErrorContains, but is not yet available in a tagged release. Revert to ErrorContains once this becomes available
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "not found")

	// role without the label should still exists, no error
	_, err = testClient.RbacV1().Roles(testNameSpace).Get(context.TODO(), role2.Name, metav1.GetOptions{})
	assert.NoError(t, err)

	// roleBinding with the label should be deleted
	_, err = testClient.RbacV1().Roles(testNameSpace).Get(context.TODO(), roleBinding.Name, metav1.GetOptions{})
	// assert.ErrorContains(t, err, "not found")
	// TODO: https://github.com/stretchr/testify/pull/1022 introduced ErrorContains, but is not yet available in a tagged release. Revert to ErrorContains once this becomes available
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "not found")

	// roleBinding without the label should still exists, no error
	_, err = testClient.RbacV1().Roles(testNameSpace).Get(context.TODO(), roleBinding2.Name, metav1.GetOptions{})
	assert.NoError(t, err)
}

func TestRemoveManagedNamespaceFromClusterSecretAfterDeletion(t *testing.T) {
	a := makeTestArgoCD()
	testClient := testclient.NewSimpleClientset()
	testNameSpace := "testNameSpace"

	secret := argoutil.NewSecretWithSuffix(a, "xyz")
	secret.Labels = map[string]string{common.ArgoCDSecretTypeLabel: "cluster"}
	secret.Data = map[string][]byte{
		"server":     []byte(common.ArgoCDDefaultServer),
		"namespaces": []byte(strings.Join([]string{testNameSpace, "testNamespace2"}, ",")),
	}

	// create secret with the label
	_, err := testClient.CoreV1().Secrets(a.Namespace).Create(context.TODO(), secret, metav1.CreateOptions{})
	assert.NoError(t, err)

	// run deleteManagedNamespaceFromClusterSecret
	assert.NoError(t, deleteManagedNamespaceFromClusterSecret(a.Namespace, testNameSpace, testClient))

	// secret should still exists with updated list of namespaces
	s, err := testClient.CoreV1().Secrets(a.Namespace).Get(context.TODO(), secret.Name, metav1.GetOptions{})
	assert.NoError(t, err)
	assert.Equal(t, "testNamespace2", string(s.Data["namespaces"]))
}

func TestRemoveManagedByLabelFromNamespaces(t *testing.T) {
	a := makeTestArgoCD()

	resObjs := []client.Object{a}
	subresObjs := []client.Object{a}
	runtimeObjs := []runtime.Object{}
	sch := makeTestReconcilerScheme(argoproj.AddToScheme)
	cl := makeTestReconcilerClient(sch, resObjs, subresObjs, runtimeObjs)
	r := makeTestReconciler(cl, sch, testclient.NewSimpleClientset())

	nsArgocd := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{
		Name: a.Namespace,
	}}
	err := r.Create(context.TODO(), nsArgocd)
	assert.NoError(t, err)

	ns := &corev1.Namespace{
		ObjectMeta: metav1.ObjectMeta{
			Name: "testNamespace",
			Labels: map[string]string{
				common.ArgoCDManagedByLabel: a.Namespace,
			},
		},
	}

	err = r.Create(context.TODO(), ns)
	assert.NoError(t, err)

	ns2 := &corev1.Namespace{
		ObjectMeta: metav1.ObjectMeta{
			Name: "testNamespace2",
			Labels: map[string]string{
				common.ArgoCDManagedByLabel: a.Namespace,
			},
		},
	}

	err = r.Create(context.TODO(), ns2)
	assert.NoError(t, err)

	ns3 := &corev1.Namespace{
		ObjectMeta: metav1.ObjectMeta{
			Name: "testNamespace3",
			Labels: map[string]string{
				common.ArgoCDManagedByLabel: "newNamespace",
			},
		},
	}

	err = r.Create(context.TODO(), ns3)
	assert.NoError(t, err)

	err = r.removeManagedByLabelFromNamespaces(a.Namespace)
	assert.NoError(t, err)

	nsList := &corev1.NamespaceList{}
	err = r.List(context.TODO(), nsList)
	assert.NoError(t, err)
	for _, n := range nsList.Items {
		if n.Name == ns3.Name {
			_, ok := n.Labels[common.ArgoCDManagedByLabel]
			assert.Equal(t, ok, true)
			continue
		}
		_, ok := n.Labels[common.ArgoCDManagedByLabel]
		assert.Equal(t, ok, false)
	}
}

func TestSetManagedNamespaces(t *testing.T) {
	a := makeTestArgoCD()

	ns1 := corev1.Namespace{
		ObjectMeta: metav1.ObjectMeta{
			Name: "test-namespace-1",
			Labels: map[string]string{
				common.ArgoCDManagedByLabel: testNamespace,
			},
		},
	}

	ns2 := corev1.Namespace{
		ObjectMeta: metav1.ObjectMeta{
			Name: "test-namespace-2",
			Labels: map[string]string{
				common.ArgoCDManagedByLabel: testNamespace,
			},
		},
	}

	ns3 := corev1.Namespace{
		ObjectMeta: metav1.ObjectMeta{
			Name: "test-namespace-3",
			Labels: map[string]string{
				common.ArgoCDManagedByLabel: "random-namespace",
			},
		},
	}

	ns4 := corev1.Namespace{
		ObjectMeta: metav1.ObjectMeta{
			Name: "test-namespace-4",
		},
	}

	resObjs := []client.Object{a, &ns1, &ns2, &ns3, &ns4}

	subresObjs := []client.Object{a}
	runtimeObjs := []runtime.Object{}
	sch := makeTestReconcilerScheme(argoproj.AddToScheme)
	cl := makeTestReconcilerClient(sch, resObjs, subresObjs, runtimeObjs)
	r := makeTestReconciler(cl, sch, testclient.NewSimpleClientset())

	err := r.setManagedNamespaces(a)
	assert.NoError(t, err)

	assert.Equal(t, len(r.ManagedNamespaces.Items), 3)
	for _, n := range r.ManagedNamespaces.Items {
		if n.Labels[common.ArgoCDManagedByLabel] != testNamespace && n.Name != testNamespace {
			t.Errorf("Expected namespace %s to be managed by Argo CD instance %s", n.Name, testNamespace)
		}
	}
}

func TestSetManagedSourceNamespaces(t *testing.T) {
	a := makeTestArgoCD()
	a.Spec = argoproj.ArgoCDSpec{
		SourceNamespaces: []string{
			"test-namespace-1",
		},
	}
	ns1 := corev1.Namespace{
		ObjectMeta: metav1.ObjectMeta{
			Name: "test-namespace-1",
			Labels: map[string]string{
				common.ArgoCDManagedByClusterArgoCDLabel: testNamespace,
			},
		},
	}

	resObjs := []client.Object{a, &ns1}
	subresObjs := []client.Object{a}
	runtimeObjs := []runtime.Object{}
	sch := makeTestReconcilerScheme(argoproj.AddToScheme)
	cl := makeTestReconcilerClient(sch, resObjs, subresObjs, runtimeObjs)
	r := makeTestReconciler(cl, sch, testclient.NewSimpleClientset())

	err := r.setManagedSourceNamespaces(a)
	assert.NoError(t, err)

	assert.Equal(t, 1, len(r.ManagedSourceNamespaces))
	assert.Contains(t, r.ManagedSourceNamespaces, "test-namespace-1")
}

func TestGetSourceNamespacesWithWildcardPatternNamespace(t *testing.T) {
	a := makeTestArgoCD()
	a.Spec = argoproj.ArgoCDSpec{
		SourceNamespaces: []string{
			"test*",
		},
	}
	ns1 := corev1.Namespace{
		ObjectMeta: metav1.ObjectMeta{
			Name: "test-namespace-1",
		},
	}

	ns2 := corev1.Namespace{
		ObjectMeta: metav1.ObjectMeta{
			Name: "test-namespace-2",
		},
	}
	ns3 := corev1.Namespace{
		ObjectMeta: metav1.ObjectMeta{
			Name: "other-namespace",
		},
	}

	resObjs := []client.Object{a, &ns1, &ns2, &ns3}
	subresObjs := []client.Object{a}
	runtimeObjs := []runtime.Object{}
	sch := makeTestReconcilerScheme(argoproj.AddToScheme)
	cl := makeTestReconcilerClient(sch, resObjs, subresObjs, runtimeObjs)
	r := makeTestReconciler(cl, sch, testclient.NewSimpleClientset())

	sourceNamespaces, err := r.getSourceNamespaces(a)
	assert.NoError(t, err)
	assert.Equal(t, 2, len(sourceNamespaces))
	assert.Contains(t, sourceNamespaces, "test-namespace-1")
	assert.Contains(t, sourceNamespaces, "test-namespace-2")
	assert.NotContains(t, sourceNamespaces, "other-namespace")
}

func TestGetSourceNamespacesWithSpecificNamespace(t *testing.T) {
	a := makeTestArgoCD()
	a.Spec = argoproj.ArgoCDSpec{
		SourceNamespaces: []string{
			"test",
		},
	}
	ns1 := corev1.Namespace{
		ObjectMeta: metav1.ObjectMeta{
			Name: "test",
		},
	}
	ns2 := corev1.Namespace{
		ObjectMeta: metav1.ObjectMeta{
			Name: "test-namespace-1",
		},
	}
	ns3 := corev1.Namespace{
		ObjectMeta: metav1.ObjectMeta{
			Name: "other-namespace",
		},
	}

	resObjs := []client.Object{a, &ns1, &ns2, &ns3}
	subresObjs := []client.Object{a}
	runtimeObjs := []runtime.Object{}
	sch := makeTestReconcilerScheme(argoproj.AddToScheme)
	cl := makeTestReconcilerClient(sch, resObjs, subresObjs, runtimeObjs)
	r := makeTestReconciler(cl, sch, testclient.NewSimpleClientset())

	sourceNamespaces, err := r.getSourceNamespaces(a)
	assert.NoError(t, err)
	assert.Equal(t, 1, len(sourceNamespaces))
	assert.Contains(t, sourceNamespaces, "test")
	assert.NotContains(t, sourceNamespaces, "test-namespace-1")
	assert.NotContains(t, sourceNamespaces, "other-namespace")
}

func TestGetSourceNamespacesWithMultipleSourceNamespaces(t *testing.T) {
	a := makeTestArgoCD()
	a.Spec = argoproj.ArgoCDSpec{
		SourceNamespaces: []string{
			"test*",
			"dev*",
		},
	}
	ns1 := corev1.Namespace{
		ObjectMeta: metav1.ObjectMeta{
			Name: "test",
		},
	}
	ns2 := corev1.Namespace{
		ObjectMeta: metav1.ObjectMeta{
			Name: "test-namespace-1",
		},
	}
	ns3 := corev1.Namespace{
		ObjectMeta: metav1.ObjectMeta{
			Name: "dev-namespace-1",
		},
	}
	ns4 := corev1.Namespace{
		ObjectMeta: metav1.ObjectMeta{
			Name: "other-namespace",
		},
	}

	resObjs := []client.Object{a, &ns1, &ns2, &ns3, &ns4}
	subresObjs := []client.Object{a}
	runtimeObjs := []runtime.Object{}
	sch := makeTestReconcilerScheme(argoproj.AddToScheme)
	cl := makeTestReconcilerClient(sch, resObjs, subresObjs, runtimeObjs)
	r := makeTestReconciler(cl, sch, testclient.NewSimpleClientset())

	sourceNamespaces, err := r.getSourceNamespaces(a)
	assert.NoError(t, err)
	assert.Equal(t, 3, len(sourceNamespaces))
	assert.Contains(t, sourceNamespaces, "test")
	assert.Contains(t, sourceNamespaces, "test-namespace-1")
	assert.Contains(t, sourceNamespaces, "dev-namespace-1")
	assert.NotContains(t, sourceNamespaces, "other-namespace")
}

func TestGetSourceNamespacesWithWildCardNamespace(t *testing.T) {
	a := makeTestArgoCD()
	a.Spec = argoproj.ArgoCDSpec{
		SourceNamespaces: []string{
			"*",
		},
	}
	ns1 := corev1.Namespace{
		ObjectMeta: metav1.ObjectMeta{
			Name: "test-namespace-1",
		},
	}
	ns2 := corev1.Namespace{
		ObjectMeta: metav1.ObjectMeta{
			Name: "test-namespace-2",
		},
	}
	ns3 := corev1.Namespace{
		ObjectMeta: metav1.ObjectMeta{
			Name: "other-namespace",
		},
	}

	resObjs := []client.Object{a, &ns1, &ns2, &ns3}
	subresObjs := []client.Object{a}
	runtimeObjs := []runtime.Object{}
	sch := makeTestReconcilerScheme(argoproj.AddToScheme)
	cl := makeTestReconcilerClient(sch, resObjs, subresObjs, runtimeObjs)
	r := makeTestReconciler(cl, sch, testclient.NewSimpleClientset())

	sourceNamespaces, err := r.getSourceNamespaces(a)
	assert.NoError(t, err)
	assert.Equal(t, 3, len(sourceNamespaces))
	assert.Contains(t, sourceNamespaces, "other-namespace")
	assert.Contains(t, sourceNamespaces, "test-namespace-1")
	assert.Contains(t, sourceNamespaces, "test-namespace-2")
}

func TestGetSourceNamespacesWithRegExpNamespace(t *testing.T) {
	a := makeTestArgoCD()
	a.Spec = argoproj.ArgoCDSpec{
		SourceNamespaces: []string{
			"/^test.*test$/",
		},
	}
	ns1 := corev1.Namespace{
		ObjectMeta: metav1.ObjectMeta{
			Name: "testtest",
		},
	}
	ns2 := corev1.Namespace{
		ObjectMeta: metav1.ObjectMeta{
			Name: "test123test",
		},
	}
	ns3 := corev1.Namespace{
		ObjectMeta: metav1.ObjectMeta{
			Name: "test-abc-test",
		},
	}

	resObjs := []client.Object{a, &ns1, &ns2, &ns3}
	subresObjs := []client.Object{a}
	runtimeObjs := []runtime.Object{}
	sch := makeTestReconcilerScheme(argoproj.AddToScheme)
	cl := makeTestReconcilerClient(sch, resObjs, subresObjs, runtimeObjs)
	r := makeTestReconciler(cl, sch, testclient.NewSimpleClientset())

	sourceNamespaces, err := r.getSourceNamespaces(a)
	assert.NoError(t, err)
	assert.Equal(t, 3, len(sourceNamespaces))
	assert.Contains(t, sourceNamespaces, "testtest")
	assert.Contains(t, sourceNamespaces, "test123test")
	assert.Contains(t, sourceNamespaces, "test-abc-test")
}

func TestGenerateRandomString(t *testing.T) {
	// verify the creation of unique strings
	s1 := GenerateRandomString(20)
	s2 := GenerateRandomString(20)
	assert.NotEqual(t, s1, s2)

	// verify length
	a, _ := b64.URLEncoding.DecodeString(s1)
	assert.Len(t, a, 20)

	b, _ := b64.URLEncoding.DecodeString(s2)
	assert.Len(t, b, 20)
}

func generateEncodedPEM(t *testing.T) []byte {
	key, err := argoutil.NewPrivateKey()
	assert.NoError(t, err)

	cert, err := argoutil.NewSelfSignedCACertificate("foo", key)
	assert.NoError(t, err)

	encoded := argoutil.EncodeCertificatePEM(cert)
	return encoded
}

// TestReconcileArgoCD_reconcileDexOAuthClientSecret verifies that getDexOAuthClientSecret
// uses the TokenRequest API to obtain a time-limited token and stores it in an Opaque
// Secret rather than creating a non-expiring kubernetes.io/service-account-token Secret.
func TestReconcileArgoCD_reconcileDexOAuthClientSecret(t *testing.T) {
	logf.SetLogger(ZapLogger(true))
	const mockToken = "mock-dex-oauth-token"

	a := makeTestArgoCD(func(ac *argoproj.ArgoCD) {
		ac.Spec.SSO = &argoproj.ArgoCDSSOSpec{
			Provider: argoproj.SSOProviderTypeDex,
			Dex: &argoproj.ArgoCDDexSpec{
				OpenShiftOAuth: true,
			},
		}
	})

	resObjs := []client.Object{a}
	subresObjs := []client.Object{a}
	runtimeObjs := []runtime.Object{}
	sch := makeTestReconcilerScheme(argoproj.AddToScheme)
	cl := makeTestReconcilerClient(sch, resObjs, subresObjs, runtimeObjs)
	r := makeTestReconciler(cl, sch, makeTestK8sClientWithTokenReactor(mockToken))

	assert.NoError(t, createNamespace(r, a.Namespace, ""))
	_, err := r.reconcileServiceAccount(common.ArgoCDDefaultDexServiceAccountName, a)
	assert.NoError(t, err)

	token, err := r.getDexOAuthClientSecret(a)
	assert.NoError(t, err)
	assert.NotNil(t, token)
	assert.Equal(t, mockToken, *token)

	// Verify an Opaque token Secret was created (not a ServiceAccountToken type Secret).
	expectedSecretName := getDexServerTokenSecretName(a)
	tokenSecret := &corev1.Secret{}
	assert.NoError(t, argoutil.FetchObject(r.Client, a.Namespace, expectedSecretName, tokenSecret))
	assert.Equal(t, corev1.SecretTypeOpaque, tokenSecret.Type)
	assert.Equal(t, mockToken, string(tokenSecret.Data["token"]))
	assert.NotEmpty(t, tokenSecret.Data["expiry"])
	expiry, parseErr := time.Parse(time.RFC3339, string(tokenSecret.Data["expiry"]))
	assert.NoError(t, parseErr, "expiry must be a valid RFC3339 timestamp")
	assert.True(t, time.Until(expiry) > 0, "token expiry must be in the future")

	// Verify the SA.Secrets list was NOT modified (no legacy token reference added).
	sa := newServiceAccountWithName(common.ArgoCDDefaultDexServiceAccountName, a)
	assert.NoError(t, argoutil.FetchObject(r.Client, a.Namespace, sa.Name, sa))
	for _, ref := range sa.Secrets {
		if strings.Contains(ref.Name, "token") {
			assert.NotEqual(t, corev1.SecretTypeServiceAccountToken,
				func() corev1.SecretType {
					s := &corev1.Secret{}
					_ = argoutil.FetchObject(r.Client, a.Namespace, ref.Name, s)
					return s.Type
				}(),
				"SA.Secrets must not reference a non-expiring ServiceAccountToken Secret")
		}
	}
}

func TestRetainKubernetesData(t *testing.T) {
	tests := []struct {
		name     string
		source   map[string]string
		live     map[string]string
		expected map[string]string
	}{
		{
			name: "Add Kubernetes-specific keys not in source",
			source: map[string]string{
				"custom-label": "custom-value",
			},
			live: map[string]string{
				"node.kubernetes.io/pod":             "true",
				"kubectl.kubernetes.io/restartedAt":  "2024-12-05T09:46:46+05:30",
				"openshift.openshift.io/restartedAt": "2024-12-05T09:46:46+05:30",
			},
			expected: map[string]string{
				"custom-label":                       "custom-value",              // unchanged
				"node.kubernetes.io/pod":             "true",                      // added
				"kubectl.kubernetes.io/restartedAt":  "2024-12-05T09:46:46+05:30", // added
				"openshift.openshift.io/restartedAt": "2024-12-05T09:46:46+05:30", // added
			},
		},
		{
			name: "Ignores non-Kubernetes-specific keys",
			source: map[string]string{
				"custom-label": "custom-value",
			},
			live: map[string]string{
				"non-k8s-key":  "non-k8s-value",
				"custom-label": "live-value",
			},
			expected: map[string]string{
				"custom-label": "custom-value", // unchanged
			},
		},
		{
			name: "Do not override existing Kubernetes-specific keys in source",
			source: map[string]string{
				"node.kubernetes.io/pod": "source-true",
			},
			live: map[string]string{
				"node.kubernetes.io/pod": "live-true", // should not override
			},
			expected: map[string]string{
				"node.kubernetes.io/pod": "source-true", // source takes precedence
			},
		},
		{
			name: "Handles empty live map",
			source: map[string]string{
				"custom-label": "custom-value",
			},
			live: map[string]string{},
			expected: map[string]string{
				"custom-label": "custom-value", // unchanged
			},
		},
		{
			name:   "Handles empty source map",
			source: map[string]string{},
			live: map[string]string{
				"openshift.io/resource": "value",
			},
			expected: map[string]string{
				"openshift.io/resource": "value", // added from live
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			addKubernetesData(tt.source, tt.live)
			assert.Equal(t, tt.expected, tt.source)
		})
	}
}

func TestUpdateStatusConditionOfArgoCD_Success(t *testing.T) {
	logf.SetLogger(ZapLogger(true))
	ctx := context.Background()
	a := makeTestArgoCD(deletedAt(time.Now()))
	resObjs := []client.Object{a}
	subresObjs := []client.Object{a}
	runtimeObjs := []runtime.Object{}
	sch := makeTestReconcilerScheme(argoproj.AddToScheme)
	cl := makeTestReconcilerClient(sch, resObjs, subresObjs, runtimeObjs)
	r := makeTestReconciler(cl, sch, testclient.NewSimpleClientset())

	argocd := argoproj.ArgoCD{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "test-rm-1",
			Namespace: "test-ns-1",
		},
	}

	assert.NoError(t, createNamespace(r, argocd.Namespace, ""))
	assert.NoError(t, r.Create(ctx, &argocd))

	assert.NoError(t, updateStatusAndConditionsOfArgoCD(ctx, createCondition(""), &argocd, &argocd.Status, r.Client, log))

	assert.Equal(t, argocd.Status.Conditions[0].Type, argoproj.ArgoCDConditionType)
	assert.Equal(t, argocd.Status.Conditions[0].Reason, argoproj.ArgoCDConditionReasonSuccess)
	assert.Equal(t, argocd.Status.Conditions[0].Message, "")
	assert.Equal(t, argocd.Status.Conditions[0].Status, metav1.ConditionTrue)
}

func TestUpdateStatusConditionOfArgoCD_Fail(t *testing.T) {
	logf.SetLogger(ZapLogger(true))
	ctx := context.Background()
	a := makeTestArgoCD(deletedAt(time.Now()))
	resObjs := []client.Object{a}
	subresObjs := []client.Object{a}
	runtimeObjs := []runtime.Object{}
	sch := makeTestReconcilerScheme(argoproj.AddToScheme)
	cl := makeTestReconcilerClient(sch, resObjs, subresObjs, runtimeObjs)
	r := makeTestReconciler(cl, sch, testclient.NewSimpleClientset())

	argocd := argoproj.ArgoCD{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "test-rm-1",
			Namespace: "test-ns-1",
		},
	}

	assert.NoError(t, createNamespace(r, argocd.Namespace, ""))
	assert.NoError(t, r.Create(ctx, &argocd))
	assert.NoError(t, updateStatusAndConditionsOfArgoCD(ctx, createCondition("some error"), &argocd, &argocd.Status, r.Client, log))

	assert.Equal(t, argocd.Status.Conditions[0].Type, argoproj.ArgoCDConditionType)
	assert.Equal(t, argocd.Status.Conditions[0].Reason, argoproj.ArgoCDConditionReasonErrorOccurred)
	assert.Equal(t, argocd.Status.Conditions[0].Message, "some error")
	assert.Equal(t, argocd.Status.Conditions[0].Status, metav1.ConditionFalse)

	// Update error condition
	assert.NoError(t, updateStatusAndConditionsOfArgoCD(ctx, createCondition("some other error"), &argocd, &argocd.Status, r.Client, log))

	assert.Equal(t, argocd.Status.Conditions[0].Type, argoproj.ArgoCDConditionType)
	assert.Equal(t, argocd.Status.Conditions[0].Reason, argoproj.ArgoCDConditionReasonErrorOccurred)
	assert.Equal(t, argocd.Status.Conditions[0].Message, "some other error")
	assert.Equal(t, argocd.Status.Conditions[0].Status, metav1.ConditionFalse)

	// Update success condition
	assert.NoError(t, updateStatusAndConditionsOfArgoCD(ctx, createCondition(""), &argocd, &argocd.Status, r.Client, log))

	assert.Equal(t, argocd.Status.Conditions[0].Type, argoproj.ArgoCDConditionType)
	assert.Equal(t, argocd.Status.Conditions[0].Reason, argoproj.ArgoCDConditionReasonSuccess)
	assert.Equal(t, argocd.Status.Conditions[0].Message, "")
	assert.Equal(t, argocd.Status.Conditions[0].Status, metav1.ConditionTrue)
}

func TestInsertOrUpdateConditionsInSlice_add_new_condition(t *testing.T) {
	logf.SetLogger(ZapLogger(true))
	existingConditions := []metav1.Condition{}
	newCondition := metav1.Condition{
		Type:    argoproj.ArgoCDConditionType,
		Status:  metav1.ConditionTrue,
		Reason:  "test reason",
		Message: "test message",
	}
	changed, conditions := insertOrUpdateConditionsInSlice(newCondition, existingConditions)

	assert.True(t, changed)
	assert.Len(t, conditions, 1)
	assert.Equal(t, conditions[0].Type, newCondition.Type)
	assert.Equal(t, conditions[0].Status, newCondition.Status)
	assert.Equal(t, conditions[0].Reason, newCondition.Reason)
	assert.Equal(t, conditions[0].Message, newCondition.Message)
}

func TestInsertOrUpdateConditionsInSlice_change_existing_condition(t *testing.T) {
	logf.SetLogger(ZapLogger(true))
	existingConditions := []metav1.Condition{
		{
			Type:    argoproj.ArgoCDConditionType,
			Status:  metav1.ConditionTrue,
			Reason:  "test reason",
			Message: "test message",
		},
	}
	newCondition := metav1.Condition{
		Type:    argoproj.ArgoCDConditionType,
		Status:  metav1.ConditionFalse,
		Reason:  "Updated test reason",
		Message: "Updated test message",
	}

	changed, conditions := insertOrUpdateConditionsInSlice(newCondition, existingConditions)

	assert.True(t, changed)
	assert.Len(t, conditions, 1)
	assert.Equal(t, conditions[0].Type, newCondition.Type)
	assert.Equal(t, conditions[0].Status, newCondition.Status)
	assert.Equal(t, conditions[0].Reason, newCondition.Reason)
	assert.Equal(t, conditions[0].Message, newCondition.Message)
}

func TestInsertOrUpdateConditionsInSlice_add_another_condition(t *testing.T) {
	logf.SetLogger(ZapLogger(true))
	newCondition := metav1.Condition{
		Type:    argoproj.ArgoCDConditionType,
		Status:  metav1.ConditionTrue,
		Reason:  "test reason",
		Message: "test message",
	}
	unrelatedCondition := metav1.Condition{
		Type:    "UnrelatedCondition",
		Status:  metav1.ConditionFalse,
		Reason:  "some reason",
		Message: "some message",
	}
	existingConditions := []metav1.Condition{
		unrelatedCondition,
	}

	changed, conditions := insertOrUpdateConditionsInSlice(newCondition, existingConditions)
	assert.True(t, changed)
	assert.Len(t, conditions, 2)

	// Check that the unrelated condition is still present
	assert.Equal(t, conditions[0].Type, unrelatedCondition.Type)
	assert.Equal(t, conditions[0].Status, unrelatedCondition.Status)
	assert.Equal(t, conditions[0].Reason, unrelatedCondition.Reason)
	assert.Equal(t, conditions[0].Message, unrelatedCondition.Message)

	// Check that the new condition was added
	assert.Equal(t, conditions[1].Type, newCondition.Type)
	assert.Equal(t, conditions[1].Status, newCondition.Status)
	assert.Equal(t, conditions[1].Reason, newCondition.Reason)
	assert.Equal(t, conditions[1].Message, newCondition.Message)
}

func TestAppendUniqueArgs(t *testing.T) {
	tests := []struct {
		name      string
		cmd       []string
		extraArgs []string
		want      []string
	}{
		{
			name:      "append new flags and values",
			cmd:       []string{"--foo", "bar"},
			extraArgs: []string{"--baz", "qux"},
			want:      []string{"--foo", "bar", "--baz", "qux"},
		},
		{
			name:      "override existing flag value",
			cmd:       []string{"--foo", "bar"},
			extraArgs: []string{"--foo", "baz"},
			want:      []string{"--foo", "baz"},
		},
		{
			name:      "add flag without value",
			cmd:       []string{"--foo", "bar"},
			extraArgs: []string{"--baz"},
			want:      []string{"--foo", "bar", "--baz"},
		},
		{
			name:      "override flag with no value to have a value",
			cmd:       []string{"--foo"},
			extraArgs: []string{"--foo", "baz"},
			want:      []string{"--foo", "baz"},
		},
		{
			name:      "append non-flag arguments",
			cmd:       []string{"--foo", "bar"},
			extraArgs: []string{"extra", "--baz", "qux"},
			want:      []string{"--foo", "bar", "extra", "--baz", "qux"},
		},
		{
			name:      "ignore duplicate non-flag arguments",
			cmd:       []string{"arg1", "arg2"},
			extraArgs: []string{"arg2", "arg3"},
			want:      []string{"arg1", "arg2", "arg2", "arg3"},
		},
		{
			name:      "add flag with two different values",
			cmd:       []string{"arg1", "arg2"},
			extraArgs: []string{"flag1", "value1", "flag1", "value2"},
			want:      []string{"arg1", "arg2", "flag1", "value1", "flag1", "value2"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := appendUniqueArgs(tt.cmd, tt.extraArgs)
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("appendUniqueArgs() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestNamespaceManagementHandlers(t *testing.T) {
	const testNamespace = "test-namespace"

	setupRBACAndSecret := func(t *testing.T, client *testclient.Clientset, argo *argoproj.ArgoCD, namespace string) string {
		t.Helper()

		role := newRole("test-role", policyRuleForApplicationController(), argo)
		role.Namespace = namespace
		_, err := client.RbacV1().Roles(namespace).Create(context.TODO(), role, metav1.CreateOptions{})
		assert.NoError(t, err)

		roleBinding := newRoleBindingWithname("test-rolebinding", argo)
		roleBinding.Namespace = namespace
		_, err = client.RbacV1().RoleBindings(namespace).Create(context.TODO(), roleBinding, metav1.CreateOptions{})
		assert.NoError(t, err)

		secret := argoutil.NewSecretWithSuffix(argo, "test")
		secret.Labels = map[string]string{common.ArgoCDSecretTypeLabel: "cluster"}
		secret.Data = map[string][]byte{
			"server":     []byte(common.ArgoCDDefaultServer),
			"namespaces": []byte(strings.Join([]string{namespace, "another-ns"}, ",")),
		}
		_, err = client.CoreV1().Secrets(argo.Namespace).Create(context.TODO(), secret, metav1.CreateOptions{})
		assert.NoError(t, err)

		return secret.Name
	}

	t.Run("HandleArgoCDNamespaceManagementUpdate test", func(t *testing.T) {
		argoCDOld := makeTestArgoCD(func(cr *argoproj.ArgoCD) {
			cr.Spec.NamespaceManagement = []argoproj.ManagedNamespaces{
				{Name: testNamespace, AllowManagedBy: true},
				{Name: "another-ns", AllowManagedBy: true},
			}
		})

		argoCDNew := makeTestArgoCD(func(cr *argoproj.ArgoCD) {
			cr.Name = "argocd-2"
			cr.Spec.NamespaceManagement = []argoproj.ManagedNamespaces{
				{Name: "another-ns", AllowManagedBy: true},
			}
		})

		// Remove the ArgoCDManagedBy label to allow cleanup to proceed
		ns := &corev1.Namespace{
			ObjectMeta: metav1.ObjectMeta{
				Name: testNamespace,
			},
		}

		resObjs := []client.Object{argoCDOld, argoCDNew, ns}
		subresObjs := []client.Object{argoCDOld, argoCDNew, ns}
		runtimeObjs := []runtime.Object{}
		sch := makeTestReconcilerScheme(argoproj.AddToScheme)
		cl := makeTestReconcilerClient(sch, resObjs, subresObjs, runtimeObjs)
		r := makeTestReconciler(cl, sch, testclient.NewSimpleClientset())

		client := testclient.NewSimpleClientset()
		secretName := setupRBACAndSecret(t, client, argoCDOld, testNamespace)

		changed := r.handleArgoCDNamespaceManagementUpdate(argoCDNew, argoCDOld, client)
		assert.True(t, changed)

		// These should now be deleted, so Get should return a "not found" error
		_, err := client.RbacV1().Roles(testNamespace).Get(context.TODO(), "test-role", metav1.GetOptions{})
		assert.ErrorContains(t, err, "not found")

		_, err = client.RbacV1().RoleBindings(testNamespace).Get(context.TODO(), "test-rolebinding", metav1.GetOptions{})
		assert.ErrorContains(t, err, "not found")

		// Secret should still be updated with the remaining namespace
		updatedSecret, err := client.CoreV1().Secrets(argoCDOld.Namespace).Get(context.TODO(), secretName, metav1.GetOptions{})
		assert.NoError(t, err)
		assert.Equal(t, "another-ns", string(updatedSecret.Data["namespaces"]))
	})

	t.Run("HandleNamespaceManagementUpdate test", func(t *testing.T) {
		argoCD := makeArgoCD()

		oldNSMgmt := &argoproj.NamespaceManagement{
			ObjectMeta: metav1.ObjectMeta{Name: "ns1", Namespace: testNamespace},
			Spec:       argoproj.NamespaceManagementSpec{ManagedBy: "old"},
		}
		newNSMgmt := &argoproj.NamespaceManagement{
			ObjectMeta: metav1.ObjectMeta{Name: "ns2", Namespace: testNamespace},
			Spec:       argoproj.NamespaceManagementSpec{ManagedBy: "new"},
		}

		ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{
			Name: "old",
		}}

		resObjs := []client.Object{argoCD, ns, oldNSMgmt, newNSMgmt}
		subresObjs := []client.Object{argoCD, ns, oldNSMgmt, newNSMgmt}
		runtimeObjs := []runtime.Object{}
		sch := makeTestReconcilerScheme(argoproj.AddToScheme)
		cl := makeTestReconcilerClient(sch, resObjs, subresObjs, runtimeObjs)
		r := makeTestReconciler(cl, sch, testclient.NewSimpleClientset())

		client := testclient.NewSimpleClientset()
		secretName := setupRBACAndSecret(t, client, argoCD, testNamespace)

		changed := r.handleNamespaceManagementUpdate(oldNSMgmt, newNSMgmt, client)
		assert.True(t, changed)

		_, err := client.RbacV1().Roles(testNamespace).Get(context.TODO(), "test-role", metav1.GetOptions{})
		assert.ErrorContains(t, err, "not found")

		_, err = client.RbacV1().RoleBindings(testNamespace).Get(context.TODO(), "test-rolebinding", metav1.GetOptions{})
		assert.ErrorContains(t, err, "not found")

		_, err = client.CoreV1().Secrets(argoCD.Namespace).Get(context.TODO(), secretName, metav1.GetOptions{})
		assert.NoError(t, err) // Still present; may or may not be updated depending on logic
	})

	t.Run("HandleNamespaceManagementDelete test", func(t *testing.T) {
		argoCD := makeArgoCD()

		nsMgmt := &argoproj.NamespaceManagement{
			ObjectMeta: metav1.ObjectMeta{Name: "ns", Namespace: testNamespace},
			Spec:       argoproj.NamespaceManagementSpec{ManagedBy: "argocd"},
		}

		resObjs := []client.Object{argoCD, nsMgmt}
		subresObjs := []client.Object{argoCD, nsMgmt}
		runtimeObjs := []runtime.Object{}
		sch := makeTestReconcilerScheme(argoproj.AddToScheme)
		cl := makeTestReconcilerClient(sch, resObjs, subresObjs, runtimeObjs)
		r := makeTestReconciler(cl, sch, testclient.NewSimpleClientset())

		client := testclient.NewSimpleClientset()
		secretName := setupRBACAndSecret(t, client, argoCD, testNamespace)

		changed := r.handleNamespaceManagementDelete(nsMgmt, client)
		assert.False(t, changed)

		_, err := client.RbacV1().Roles(testNamespace).Get(context.TODO(), "test-role", metav1.GetOptions{})
		assert.ErrorContains(t, err, "not found")

		_, err = client.RbacV1().RoleBindings(testNamespace).Get(context.TODO(), "test-rolebinding", metav1.GetOptions{})
		assert.ErrorContains(t, err, "not found")

		_, err = client.CoreV1().Secrets(argoCD.Namespace).Get(context.TODO(), secretName, metav1.GetOptions{})
		assert.NoError(t, err)
	})
}

func TestGetNamespacesToDelete(t *testing.T) {
	tests := []struct {
		name           string
		oldList        []argoproj.ManagedNamespaces
		newList        []argoproj.ManagedNamespaces
		allNamespaces  []string
		expectedDelete []string
	}{
		{
			name: "no change between old and new lists",
			oldList: []argoproj.ManagedNamespaces{
				{Name: "dev-*", AllowManagedBy: true},
			},
			newList: []argoproj.ManagedNamespaces{
				{Name: "dev-*", AllowManagedBy: true},
			},
			allNamespaces:  []string{"dev-a", "dev-b"},
			expectedDelete: []string{},
		},
		{
			name: "namespace removed in new list",
			oldList: []argoproj.ManagedNamespaces{
				{Name: "team-*", AllowManagedBy: true},
			},
			newList:        []argoproj.ManagedNamespaces{},
			allNamespaces:  []string{"team-alpha", "team-beta"},
			expectedDelete: []string{"team-alpha", "team-beta"},
		},
		{
			name: "AllowManagedBy changed",
			oldList: []argoproj.ManagedNamespaces{
				{Name: "qa-*", AllowManagedBy: true},
			},
			newList: []argoproj.ManagedNamespaces{
				{Name: "qa-*", AllowManagedBy: false},
			},
			allNamespaces:  []string{"qa-1", "qa-2"},
			expectedDelete: []string{"qa-1", "qa-2"},
		},
		{
			name: "mixed match and change",
			oldList: []argoproj.ManagedNamespaces{
				{Name: "app-*", AllowManagedBy: true},
				{Name: "sys-*", AllowManagedBy: true},
			},
			newList: []argoproj.ManagedNamespaces{
				{Name: "app-*", AllowManagedBy: true},
			},
			allNamespaces:  []string{"app-x", "sys-y"},
			expectedDelete: []string{"sys-y"},
		},
		{
			name: "new list has new namespace pattern, should not be deleted",
			oldList: []argoproj.ManagedNamespaces{
				{Name: "a-*", AllowManagedBy: true},
			},
			newList: []argoproj.ManagedNamespaces{
				{Name: "a-*", AllowManagedBy: true},
				{Name: "b-*", AllowManagedBy: true},
			},
			allNamespaces:  []string{"a-1", "b-1"},
			expectedDelete: []string{},
		},
		{
			name: "no match in allNamespaces, nothing to delete",
			oldList: []argoproj.ManagedNamespaces{
				{Name: "zzz-*", AllowManagedBy: true},
			},
			newList:        []argoproj.ManagedNamespaces{},
			allNamespaces:  []string{"abc", "def"},
			expectedDelete: []string{},
		},
		{
			name:           "empty old and new lists",
			oldList:        []argoproj.ManagedNamespaces{},
			newList:        []argoproj.ManagedNamespaces{},
			allNamespaces:  []string{"dev1", "dev2"},
			expectedDelete: []string{},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := getNamespacesToDelete(tt.oldList, tt.newList, tt.allNamespaces)
			assert.ElementsMatch(t, tt.expectedDelete, result)
		})
	}
}

func TestGetClusterDomain(t *testing.T) {
	tests := []struct {
		name           string
		clusterDomain  string
		expectedDomain string
	}{
		{
			name:           "default cluster domain when not specified",
			clusterDomain:  "",
			expectedDomain: "cluster.local",
		},
		{
			name:           "custom cluster domain",
			clusterDomain:  "CLUSTER_ID.cluster.local",
			expectedDomain: "CLUSTER_ID.cluster.local",
		},
		{
			name:           "custom domain for different cloud provider",
			clusterDomain:  "eks.amazonaws.com",
			expectedDomain: "eks.amazonaws.com",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			a := makeTestArgoCD()
			a.Spec.ClusterDomain = tt.clusterDomain

			result := argoutil.GetClusterDomain(a)
			assert.Equal(t, tt.expectedDomain, result)
		})
	}
}

func TestFqdnServiceRefWithCustomDomain(t *testing.T) {
	tests := []struct {
		name          string
		service       string
		port          int
		clusterDomain string
		expectedFQDN  string
	}{
		{
			name:          "default cluster domain",
			service:       "redis",
			port:          6379,
			clusterDomain: "",
			expectedFQDN:  "argocd-redis.argocd.svc.cluster.local.:6379",
		},
		{
			name:          "custom cluster domain",
			service:       "redis",
			port:          6379,
			clusterDomain: "CLUSTER_ID.cluster.local",
			expectedFQDN:  "argocd-redis.argocd.svc.CLUSTER_ID.cluster.local.:6379",
		},
		{
			name:          "repo server with custom domain",
			service:       "repo-server",
			port:          8081,
			clusterDomain: "eks.amazonaws.com",
			expectedFQDN:  "argocd-repo-server.argocd.svc.eks.amazonaws.com.:8081",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			a := makeTestArgoCD()
			a.Spec.ClusterDomain = tt.clusterDomain

			result := argoutil.FqdnServiceRef(tt.service, tt.port, a)
			assert.Equal(t, tt.expectedFQDN, result)
		})
	}
}

func TestGetRedisServerAddressWithCustomDomain(t *testing.T) {
	tests := []struct {
		name          string
		clusterDomain string
		haEnabled     bool
		remoteRedis   *string
		expectedAddr  string
	}{
		{
			name:          "default cluster domain - standalone redis",
			clusterDomain: "",
			haEnabled:     false,
			expectedAddr:  "argocd-redis.argocd.svc.cluster.local.:6379",
		},
		{
			name:          "custom cluster domain - standalone redis",
			clusterDomain: "CLUSTER_ID.cluster.local",
			haEnabled:     false,
			expectedAddr:  "argocd-redis.argocd.svc.CLUSTER_ID.cluster.local.:6379",
		},
		{
			name:          "custom cluster domain - HA redis",
			clusterDomain: "eks.amazonaws.com",
			haEnabled:     true,
			expectedAddr:  "argocd-redis-ha-haproxy.argocd.svc.eks.amazonaws.com.:6379",
		},
		{
			name:         "remote redis - custom domain ignored",
			remoteRedis:  new("remote-redis:6379"),
			expectedAddr: "remote-redis:6379",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			a := makeTestArgoCD()
			a.Spec.ClusterDomain = tt.clusterDomain
			a.Spec.HA.Enabled = tt.haEnabled
			a.Spec.Redis.Remote = tt.remoteRedis

			result := argoutil.GetRedisServerAddress(a)
			assert.Equal(t, tt.expectedAddr, result)
		})
	}
}

func TestGetDexServerAddressWithCustomDomain(t *testing.T) {
	tests := []struct {
		name          string
		clusterDomain string
		expectedAddr  string
	}{
		{
			name:          "default cluster domain",
			clusterDomain: "",
			expectedAddr:  "https://argocd-dex-server.argocd.svc.cluster.local.:5556",
		},
		{
			name:          "custom cluster domain",
			clusterDomain: "CLUSTER_ID.cluster.local",
			expectedAddr:  "https://argocd-dex-server.argocd.svc.CLUSTER_ID.cluster.local.:5556",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			a := makeTestArgoCD()
			a.Spec.ClusterDomain = tt.clusterDomain

			result := getDexServerAddress(a)
			assert.Equal(t, tt.expectedAddr, result)
		})
	}
}

func TestGetRepoServerAddressWithCustomDomain(t *testing.T) {
	tests := []struct {
		name          string
		clusterDomain string
		remoteRepo    *string
		expectedAddr  string
	}{
		{
			name:          "default cluster domain",
			clusterDomain: "",
			expectedAddr:  "argocd-repo-server.argocd.svc.cluster.local.:8081",
		},
		{
			name:          "custom cluster domain",
			clusterDomain: "CLUSTER_ID.cluster.local",
			expectedAddr:  "argocd-repo-server.argocd.svc.CLUSTER_ID.cluster.local.:8081",
		},
		{
			name:         "remote repo server - custom domain ignored",
			remoteRepo:   new("remote-repo:8081"),
			expectedAddr: "remote-repo:8081",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			a := makeTestArgoCD()
			a.Spec.ClusterDomain = tt.clusterDomain
			a.Spec.Repo.Remote = tt.remoteRepo

			result := getRepoServerAddress(a)
			assert.Equal(t, tt.expectedAddr, result)
		})
	}
}

func TestHandleArgoCDNamespaceManagementUpdate_PreservesUnrelatedRBAC(t *testing.T) {
	tenantArgoOld := &argoproj.ArgoCD{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "tenant-argocd",
			Namespace: "tenant",
		},
		Spec: argoproj.ArgoCDSpec{
			NamespaceManagement: []argoproj.ManagedNamespaces{
				{Name: "victim", AllowManagedBy: true},
			},
		},
	}
	tenantArgoNew := &argoproj.ArgoCD{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "tenant-argocd",
			Namespace: "tenant",
		},
		Spec: argoproj.ArgoCDSpec{
			NamespaceManagement: []argoproj.ManagedNamespaces{},
		},
	}

	tenantNSObj := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "tenant"}}
	victimNSObj := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "victim"}}

	resObjs := []client.Object{tenantArgoNew, tenantNSObj, victimNSObj}
	subresObjs := []client.Object{tenantArgoNew, tenantNSObj, victimNSObj}
	sch := makeTestReconcilerScheme(argoproj.AddToScheme)
	cl := makeTestReconcilerClient(sch, resObjs, subresObjs, []runtime.Object{})
	k8sClient := testclient.NewSimpleClientset()
	r := makeTestReconciler(cl, sch, k8sClient)

	// Create victim-argocd-role and victim-argocd-rolebinding (unrelated to tenant, must NOT be deleted)
	victimRole := &rbacv1.Role{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "victim-argocd-role",
			Namespace: "victim",
			Labels: map[string]string{
				"app.kubernetes.io/part-of": "argocd",
			},
		},
		Rules: []rbacv1.PolicyRule{
			{
				APIGroups: []string{""},
				Resources: []string{"pods"},
				Verbs:     []string{"get", "list"},
			},
		},
	}
	_, err := k8sClient.RbacV1().Roles("victim").Create(context.TODO(), victimRole, metav1.CreateOptions{})
	assert.NoError(t, err)

	victimRB := &rbacv1.RoleBinding{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "victim-argocd-rolebinding",
			Namespace: "victim",
			Labels: map[string]string{
				"app.kubernetes.io/part-of": "argocd",
			},
		},
		Subjects: []rbacv1.Subject{
			{
				Kind:      "ServiceAccount",
				Name:      "default",
				Namespace: "victim",
			},
		},
		RoleRef: rbacv1.RoleRef{
			APIGroup: "rbac.authorization.k8s.io",
			Kind:     "Role",
			Name:     "victim-argocd-role",
		},
	}
	_, err = k8sClient.RbacV1().RoleBindings("victim").Create(context.TODO(), victimRB, metav1.CreateOptions{})
	assert.NoError(t, err)

	// Create tenant-owned Role and RoleBinding in victim namespace (belonging to tenant-argocd, SHOULD be deleted)
	tenantRole := &rbacv1.Role{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "tenant-argocd-application-controller",
			Namespace: "victim",
			Labels: map[string]string{
				"app.kubernetes.io/part-of":    "argocd",
				"app.kubernetes.io/managed-by": "tenant-argocd",
			},
			Annotations: map[string]string{
				"argocds.argoproj.io/name":      "tenant-argocd",
				"argocds.argoproj.io/namespace": "tenant",
			},
		},
	}
	_, err = k8sClient.RbacV1().Roles("victim").Create(context.TODO(), tenantRole, metav1.CreateOptions{})
	assert.NoError(t, err)

	tenantRB := &rbacv1.RoleBinding{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "tenant-argocd-application-controller",
			Namespace: "victim",
			Labels: map[string]string{
				"app.kubernetes.io/part-of":    "argocd",
				"app.kubernetes.io/managed-by": "tenant-argocd",
			},
			Annotations: map[string]string{
				"argocds.argoproj.io/name":      "tenant-argocd",
				"argocds.argoproj.io/namespace": "tenant",
			},
		},
		Subjects: []rbacv1.Subject{
			{
				Kind:      "ServiceAccount",
				Name:      "tenant-argocd-argocd-application-controller",
				Namespace: "tenant",
			},
		},
		RoleRef: rbacv1.RoleRef{
			APIGroup: "rbac.authorization.k8s.io",
			Kind:     "Role",
			Name:     "tenant-argocd-application-controller",
		},
	}
	_, err = k8sClient.RbacV1().RoleBindings("victim").Create(context.TODO(), tenantRB, metav1.CreateOptions{})
	assert.NoError(t, err)

	// Create an unrelated unbound Role named "tenant-argocd-readers" (has cr.Name prefix, labeled part-of: argocd,
	// but without managed-by label / ownership annotations). It must NOT be deleted based on name prefix alone!
	unrelatedPrefixedRole := &rbacv1.Role{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "tenant-argocd-readers",
			Namespace: "victim",
			Labels: map[string]string{
				"app.kubernetes.io/part-of": "argocd",
			},
		},
	}
	_, err = k8sClient.RbacV1().Roles("victim").Create(context.TODO(), unrelatedPrefixedRole, metav1.CreateOptions{})
	assert.NoError(t, err)

	// Create legacy tenant Role (has managed-by and part-of labels, but NO annotations)
	// and a tenant RoleBinding referencing it. It SHOULD be cleaned up!
	tenantLegacyRole := &rbacv1.Role{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "tenant-legacy-role",
			Namespace: "victim",
			Labels: map[string]string{
				"app.kubernetes.io/part-of":    "argocd",
				"app.kubernetes.io/managed-by": "tenant-argocd",
			},
		},
	}
	_, err = k8sClient.RbacV1().Roles("victim").Create(context.TODO(), tenantLegacyRole, metav1.CreateOptions{})
	assert.NoError(t, err)

	tenantLegacyRB := &rbacv1.RoleBinding{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "tenant-legacy-rolebinding",
			Namespace: "victim",
			Labels: map[string]string{
				"app.kubernetes.io/part-of":    "argocd",
				"app.kubernetes.io/managed-by": "tenant-argocd",
			},
		},
		Subjects: []rbacv1.Subject{
			{
				Kind:      "ServiceAccount",
				Name:      "tenant-argocd-argocd-application-controller",
				Namespace: "tenant",
			},
		},
		RoleRef: rbacv1.RoleRef{
			APIGroup: "rbac.authorization.k8s.io",
			Kind:     "Role",
			Name:     "tenant-legacy-role",
		},
	}
	_, err = k8sClient.RbacV1().RoleBindings("victim").Create(context.TODO(), tenantLegacyRB, metav1.CreateOptions{})
	assert.NoError(t, err)

	// Create tenant Role that is also referenced by an unlabeled user RoleBinding.
	// It should NOT be deleted because an unlabeled RoleBinding still references it!
	tenantRoleWithUserBinding := &rbacv1.Role{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "tenant-bound-by-user-role",
			Namespace: "victim",
			Labels: map[string]string{
				"app.kubernetes.io/part-of":    "argocd",
				"app.kubernetes.io/managed-by": "tenant-argocd",
			},
			Annotations: map[string]string{
				"argocds.argoproj.io/name":      "tenant-argocd",
				"argocds.argoproj.io/namespace": "tenant",
			},
		},
	}
	_, err = k8sClient.RbacV1().Roles("victim").Create(context.TODO(), tenantRoleWithUserBinding, metav1.CreateOptions{})
	assert.NoError(t, err)

	userUnlabeledRB := &rbacv1.RoleBinding{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "user-unlabeled-rolebinding",
			Namespace: "victim",
		},
		Subjects: []rbacv1.Subject{
			{
				Kind:      "User",
				Name:      "alice",
				Namespace: "victim",
			},
		},
		RoleRef: rbacv1.RoleRef{
			APIGroup: "rbac.authorization.k8s.io",
			Kind:     "Role",
			Name:     "tenant-bound-by-user-role",
		},
	}
	_, err = k8sClient.RbacV1().RoleBindings("victim").Create(context.TODO(), userUnlabeledRB, metav1.CreateOptions{})
	assert.NoError(t, err)

	// Create a shared Role (labeled with part-of: argocd, but not owned by tenant-argocd)
	// and a tenant RoleBinding referencing it. The tenant RoleBinding should be deleted on cleanup,
	// but the shared Role must NOT be deleted.
	sharedRole := &rbacv1.Role{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "shared-argocd-role",
			Namespace: "victim",
			Labels: map[string]string{
				"app.kubernetes.io/part-of": "argocd",
			},
		},
	}
	_, err = k8sClient.RbacV1().Roles("victim").Create(context.TODO(), sharedRole, metav1.CreateOptions{})
	assert.NoError(t, err)

	tenantSharedRB := &rbacv1.RoleBinding{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "tenant-argocd-shared-binding",
			Namespace: "victim",
			Labels: map[string]string{
				"app.kubernetes.io/part-of":    "argocd",
				"app.kubernetes.io/managed-by": "tenant-argocd",
			},
		},
		Subjects: []rbacv1.Subject{
			{
				Kind:      "ServiceAccount",
				Name:      "tenant-argocd-argocd-application-controller",
				Namespace: "tenant",
			},
		},
		RoleRef: rbacv1.RoleRef{
			APIGroup: "rbac.authorization.k8s.io",
			Kind:     "Role",
			Name:     "shared-argocd-role",
		},
	}
	_, err = k8sClient.RbacV1().RoleBindings("victim").Create(context.TODO(), tenantSharedRB, metav1.CreateOptions{})
	assert.NoError(t, err)

	// Trigger handleArgoCDNamespaceManagementUpdate
	changed := r.handleArgoCDNamespaceManagementUpdate(tenantArgoNew, tenantArgoOld, k8sClient)
	assert.True(t, changed)

	// Check that victim role and rolebinding survived!
	_, err = k8sClient.RbacV1().Roles("victim").Get(context.TODO(), "victim-argocd-role", metav1.GetOptions{})
	assert.NoError(t, err, "victim-argocd-role should NOT be deleted!")

	_, err = k8sClient.RbacV1().RoleBindings("victim").Get(context.TODO(), "victim-argocd-rolebinding", metav1.GetOptions{})
	assert.NoError(t, err, "victim-argocd-rolebinding should NOT be deleted!")

	// Check that unrelated role with matching name prefix survived!
	_, err = k8sClient.RbacV1().Roles("victim").Get(context.TODO(), "tenant-argocd-readers", metav1.GetOptions{})
	assert.NoError(t, err, "tenant-argocd-readers should NOT be deleted based on name prefix alone!")

	// Check that shared role survived even though tenant's binding referenced it!
	_, err = k8sClient.RbacV1().Roles("victim").Get(context.TODO(), "shared-argocd-role", metav1.GetOptions{})
	assert.NoError(t, err, "shared-argocd-role should NOT be deleted even though tenant binding referenced it!")

	_, err = k8sClient.RbacV1().RoleBindings("victim").Get(context.TODO(), "tenant-argocd-shared-binding", metav1.GetOptions{})
	assert.ErrorContains(t, err, "not found")

	// Check that tenant-owned role and rolebinding were cleaned up!
	_, err = k8sClient.RbacV1().Roles("victim").Get(context.TODO(), "tenant-argocd-application-controller", metav1.GetOptions{})
	assert.ErrorContains(t, err, "not found")

	_, err = k8sClient.RbacV1().RoleBindings("victim").Get(context.TODO(), "tenant-argocd-application-controller", metav1.GetOptions{})
	assert.ErrorContains(t, err, "not found")

	// Check that legacy role and rolebinding were cleaned up!
	_, err = k8sClient.RbacV1().Roles("victim").Get(context.TODO(), "tenant-legacy-role", metav1.GetOptions{})
	assert.ErrorContains(t, err, "not found")

	_, err = k8sClient.RbacV1().RoleBindings("victim").Get(context.TODO(), "tenant-legacy-rolebinding", metav1.GetOptions{})
	assert.ErrorContains(t, err, "not found")

	// Check that tenant role bound by unlabeled user binding was KEPT!
	_, err = k8sClient.RbacV1().Roles("victim").Get(context.TODO(), "tenant-bound-by-user-role", metav1.GetOptions{})
	assert.NoError(t, err, "tenant-bound-by-user-role must NOT be deleted because user binding still references it!")
}

func TestHandleArgoCDNamespaceManagementUpdate_SameNameDifferentNamespaces(t *testing.T) {
	tenantNSObj := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "tenant-ns"}}
	managedNSObj := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "managed-target"}}

	// Instance 1: victim-ns/argocd
	// Instance 2: tenant-ns/argocd
	// Both named "argocd", but in different namespaces!
	tenantArgoOld := &argoproj.ArgoCD{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "argocd",
			Namespace: "tenant-ns",
		},
		Spec: argoproj.ArgoCDSpec{
			NamespaceManagement: []argoproj.ManagedNamespaces{
				{Name: "managed-target"},
			},
		},
	}
	tenantArgoNew := &argoproj.ArgoCD{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "argocd",
			Namespace: "tenant-ns",
		},
		Spec: argoproj.ArgoCDSpec{
			NamespaceManagement: []argoproj.ManagedNamespaces{},
		},
	}

	resObjs := []client.Object{tenantArgoNew, tenantNSObj, managedNSObj}
	subresObjs := []client.Object{tenantArgoNew, tenantNSObj, managedNSObj}
	sch := makeTestReconcilerScheme(argoproj.AddToScheme)
	cl := makeTestReconcilerClient(sch, resObjs, subresObjs, []runtime.Object{})
	k8sClient := testclient.NewSimpleClientset()
	r := makeTestReconciler(cl, sch, k8sClient)

	// In "managed-target", victim-ns/argocd has created a Role and RoleBinding with managed-by=argocd
	victimRole := &rbacv1.Role{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "argocd-application-controller",
			Namespace: "managed-target",
			Labels: map[string]string{
				"app.kubernetes.io/part-of":    "argocd",
				"app.kubernetes.io/managed-by": "argocd",
			},
			Annotations: map[string]string{
				"argocds.argoproj.io/name":      "argocd",
				"argocds.argoproj.io/namespace": "victim-ns",
			},
		},
	}
	_, err := k8sClient.RbacV1().Roles("managed-target").Create(context.TODO(), victimRole, metav1.CreateOptions{})
	assert.NoError(t, err)

	victimRB := &rbacv1.RoleBinding{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "argocd-application-controller",
			Namespace: "managed-target",
			Labels: map[string]string{
				"app.kubernetes.io/part-of":    "argocd",
				"app.kubernetes.io/managed-by": "argocd",
			},
			Annotations: map[string]string{
				"argocds.argoproj.io/name":      "argocd",
				"argocds.argoproj.io/namespace": "victim-ns",
			},
		},
		Subjects: []rbacv1.Subject{
			{
				Kind:      "ServiceAccount",
				Name:      "argocd-application-controller",
				Namespace: "victim-ns",
			},
		},
		RoleRef: rbacv1.RoleRef{
			APIGroup: "rbac.authorization.k8s.io",
			Kind:     "Role",
			Name:     "argocd-application-controller",
		},
	}
	_, err = k8sClient.RbacV1().RoleBindings("managed-target").Create(context.TODO(), victimRB, metav1.CreateOptions{})
	assert.NoError(t, err)

	// In "managed-target", tenant-ns/argocd has created a Role and RoleBinding with managed-by=argocd
	tenantRole := &rbacv1.Role{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "argocd-server",
			Namespace: "managed-target",
			Labels: map[string]string{
				"app.kubernetes.io/part-of":    "argocd",
				"app.kubernetes.io/managed-by": "argocd",
			},
			Annotations: map[string]string{
				"argocds.argoproj.io/name":      "argocd",
				"argocds.argoproj.io/namespace": "tenant-ns",
			},
		},
	}
	_, err = k8sClient.RbacV1().Roles("managed-target").Create(context.TODO(), tenantRole, metav1.CreateOptions{})
	assert.NoError(t, err)

	tenantRB := &rbacv1.RoleBinding{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "argocd-server",
			Namespace: "managed-target",
			Labels: map[string]string{
				"app.kubernetes.io/part-of":    "argocd",
				"app.kubernetes.io/managed-by": "argocd",
			},
			Annotations: map[string]string{
				"argocds.argoproj.io/name":      "argocd",
				"argocds.argoproj.io/namespace": "tenant-ns",
			},
		},
		Subjects: []rbacv1.Subject{
			{
				Kind:      "ServiceAccount",
				Name:      "argocd-server",
				Namespace: "tenant-ns",
			},
		},
		RoleRef: rbacv1.RoleRef{
			APIGroup: "rbac.authorization.k8s.io",
			Kind:     "Role",
			Name:     "argocd-server",
		},
	}
	_, err = k8sClient.RbacV1().RoleBindings("managed-target").Create(context.TODO(), tenantRB, metav1.CreateOptions{})
	assert.NoError(t, err)

	// Now tenant-ns/argocd removes managed-target from its managed namespaces
	changed := r.handleArgoCDNamespaceManagementUpdate(tenantArgoNew, tenantArgoOld, k8sClient)
	assert.True(t, changed)

	// victim-ns/argocd RBAC MUST survive despite having managed-by=argocd!
	_, err = k8sClient.RbacV1().Roles("managed-target").Get(context.TODO(), "argocd-application-controller", metav1.GetOptions{})
	assert.NoError(t, err, "victim-ns/argocd role must NOT be deleted!")

	_, err = k8sClient.RbacV1().RoleBindings("managed-target").Get(context.TODO(), "argocd-application-controller", metav1.GetOptions{})
	assert.NoError(t, err, "victim-ns/argocd rolebinding must NOT be deleted!")

	// tenant-ns/argocd RBAC must be deleted
	_, err = k8sClient.RbacV1().Roles("managed-target").Get(context.TODO(), "argocd-server", metav1.GetOptions{})
	assert.ErrorContains(t, err, "not found")

	_, err = k8sClient.RbacV1().RoleBindings("managed-target").Get(context.TODO(), "argocd-server", metav1.GetOptions{})
	assert.ErrorContains(t, err, "not found")
}

// addDeletePreconditionReactor makes the fake clientset honour delete preconditions, which it
// otherwise ignores: a real API server rejects the delete with a Conflict when the stored object's
// UID or resource version differs from the precondition.
func addDeletePreconditionReactor(t *testing.T, clientset *testclient.Clientset, resource string) {
	t.Helper()
	clientset.PrependReactor("delete", resource, func(action k8stesting.Action) (bool, runtime.Object, error) {
		del, ok := action.(k8stesting.DeleteActionImpl)
		if !ok || del.DeleteOptions.Preconditions == nil {
			return false, nil, nil
		}
		preconditions := del.DeleteOptions.Preconditions
		stored, err := clientset.Tracker().Get(action.GetResource(), action.GetNamespace(), del.Name)
		if err != nil {
			// Let the default reactor report NotFound.
			return false, nil, nil
		}
		accessor, err := meta.Accessor(stored)
		if err != nil {
			t.Fatalf("unexpected object in tracker for %s/%s: %v", action.GetNamespace(), del.Name, err)
		}
		conflict := func(format string, args ...interface{}) (bool, runtime.Object, error) {
			return true, nil, apierrors.NewConflict(action.GetResource().GroupResource(), del.Name, fmt.Errorf(format, args...))
		}
		if preconditions.UID != nil && accessor.GetUID() != *preconditions.UID {
			return conflict("UID in precondition: %s, UID in object meta: %s", *preconditions.UID, accessor.GetUID())
		}
		if preconditions.ResourceVersion != nil && accessor.GetResourceVersion() != *preconditions.ResourceVersion {
			return conflict("resource version in precondition: %s, resource version in object meta: %s",
				*preconditions.ResourceVersion, accessor.GetResourceVersion())
		}
		return false, nil, nil
	})
}

// replaceRoleBindingOnDelete simulates another controller replacing a RoleBinding (same name and
// RoleRef, new UID) just before our delete lands, for the first `times` attempts.
// Must be registered after addDeletePreconditionReactor, so that it runs before it.
func replaceRoleBindingOnDelete(t *testing.T, clientset *testclient.Clientset, name string, times int, mutate func(*rbacv1.RoleBinding)) {
	t.Helper()
	replacements := 0
	clientset.PrependReactor("delete", "rolebindings", func(action k8stesting.Action) (bool, runtime.Object, error) {
		del, ok := action.(k8stesting.DeleteActionImpl)
		if !ok || del.Name != name || replacements >= times {
			return false, nil, nil
		}
		// Go through the tracker rather than the clientset: a reactor runs while the fake holds its
		// own lock, so calling back into the clientset from here deadlocks.
		stored, err := clientset.Tracker().Get(action.GetResource(), action.GetNamespace(), name)
		if err != nil {
			t.Fatalf("failed to read role binding %s to replace it: %v", name, err)
		}
		storedRB, ok := stored.(*rbacv1.RoleBinding)
		if !ok {
			t.Fatalf("unexpected object type in tracker for role binding %s: %T", name, stored)
		}
		replacements++
		replacement := storedRB.DeepCopy()
		replacement.UID = types.UID(fmt.Sprintf("%s-replacement-%d", name, replacements))
		if mutate != nil {
			mutate(replacement)
		}
		if err := clientset.Tracker().Update(action.GetResource(), replacement, action.GetNamespace()); err != nil {
			t.Fatalf("failed to replace role binding %s: %v", name, err)
		}
		return false, nil, nil
	})
}

// newOwnedRBACForTest returns a Role plus a RoleBinding referencing it, both labelled and annotated
// as belonging to the given ArgoCD instance.
func newOwnedRBACForTest(cr *argoproj.ArgoCD, targetNS, name string) (*rbacv1.Role, *rbacv1.RoleBinding) {
	ownershipLabels := map[string]string{
		common.ArgoCDKeyPartOf:    common.ArgoCDAppName,
		common.ArgoCDKeyManagedBy: cr.Name,
	}
	ownershipAnnotations := map[string]string{
		common.AnnotationName:      cr.Name,
		common.AnnotationNamespace: cr.Namespace,
	}

	role := &rbacv1.Role{
		ObjectMeta: metav1.ObjectMeta{
			Name:        name,
			Namespace:   targetNS,
			UID:         types.UID(name + "-role-uid"),
			Labels:      ownershipLabels,
			Annotations: ownershipAnnotations,
		},
		Rules: []rbacv1.PolicyRule{{APIGroups: []string{""}, Resources: []string{"pods"}, Verbs: []string{"get", "list"}}},
	}

	roleBinding := &rbacv1.RoleBinding{
		ObjectMeta: metav1.ObjectMeta{
			Name:        name,
			Namespace:   targetNS,
			UID:         types.UID(name + "-rolebinding-uid"),
			Labels:      ownershipLabels,
			Annotations: ownershipAnnotations,
		},
		Subjects: []rbacv1.Subject{{
			Kind:      rbacv1.ServiceAccountKind,
			Name:      cr.Name + "-argocd-application-controller",
			Namespace: cr.Namespace,
		}},
		RoleRef: rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "Role", Name: name},
	}

	return role, roleBinding
}

// TestDeleteRBACsForNamespaceRoleBindingDeleteConflict asserts that a delete conflict is not
// mistaken for a deletion: the replacement binding may still need the Role.
func TestDeleteRBACsForNamespaceRoleBindingDeleteConflict(t *testing.T) {
	const targetNS = "victim"
	const rbacName = "tenant-argocd-application-controller"

	cr := &argoproj.ArgoCD{ObjectMeta: metav1.ObjectMeta{Name: "tenant-argocd", Namespace: "tenant"}}

	setup := func(t *testing.T) *testclient.Clientset {
		t.Helper()
		role, roleBinding := newOwnedRBACForTest(cr, targetNS, rbacName)
		k8sClient := testclient.NewSimpleClientset(role, roleBinding)
		addDeletePreconditionReactor(t, k8sClient, "rolebindings")
		addDeletePreconditionReactor(t, k8sClient, "roles")
		return k8sClient
	}

	t.Run("replacement that is not owned by the instance keeps its Role", func(t *testing.T) {
		k8sClient := setup(t)
		// The replacement keeps the same RoleRef but now belongs to a different instance, so cleanup
		// must leave both the replacement and the Role it grants in place.
		replaceRoleBindingOnDelete(t, k8sClient, rbacName, 1, func(rb *rbacv1.RoleBinding) {
			rb.Labels[common.ArgoCDKeyManagedBy] = "other-argocd"
			rb.Annotations[common.AnnotationName] = "other-argocd"
			rb.Annotations[common.AnnotationNamespace] = "other"
			rb.Subjects = []rbacv1.Subject{{
				Kind:      rbacv1.ServiceAccountKind,
				Name:      "other-argocd-argocd-application-controller",
				Namespace: "other",
			}}
		})

		assert.NoError(t, deleteRBACsForNamespace(targetNS, k8sClient, cr))

		// The Role must survive: the replacement binding still grants it.
		_, err := k8sClient.RbacV1().Roles(targetNS).Get(context.TODO(), rbacName, metav1.GetOptions{})
		assert.NoError(t, err)

		rb, err := k8sClient.RbacV1().RoleBindings(targetNS).Get(context.TODO(), rbacName, metav1.GetOptions{})
		assert.NoError(t, err)
		assert.Equal(t, "other-argocd", rb.Labels[common.ArgoCDKeyManagedBy])
	})

	t.Run("replacement that is still owned by the instance is cleaned up on retry", func(t *testing.T) {
		k8sClient := setup(t)
		// The replacement is indistinguishable from the original apart from its UID, so the retry
		// deletes it and the Role becomes an orphan that cleanup can remove.
		replaceRoleBindingOnDelete(t, k8sClient, rbacName, 1, nil)

		assert.NoError(t, deleteRBACsForNamespace(targetNS, k8sClient, cr))

		_, err := k8sClient.RbacV1().RoleBindings(targetNS).Get(context.TODO(), rbacName, metav1.GetOptions{})
		assert.ErrorContains(t, err, "not found")

		_, err = k8sClient.RbacV1().Roles(targetNS).Get(context.TODO(), rbacName, metav1.GetOptions{})
		assert.ErrorContains(t, err, "not found")
	})

	t.Run("repeated replacement returns an error and never deletes the Role", func(t *testing.T) {
		k8sClient := setup(t)
		replaceRoleBindingOnDelete(t, k8sClient, rbacName, rbacCleanupMaxAttempts+1, nil)

		err := deleteRBACsForNamespace(targetNS, k8sClient, cr)
		assert.ErrorContains(t, err, "resources kept changing")

		_, err = k8sClient.RbacV1().Roles(targetNS).Get(context.TODO(), rbacName, metav1.GetOptions{})
		assert.NoError(t, err)

		_, err = k8sClient.RbacV1().RoleBindings(targetNS).Get(context.TODO(), rbacName, metav1.GetOptions{})
		assert.NoError(t, err)
	})

	t.Run("role binding that is already gone does not protect its Role", func(t *testing.T) {
		k8sClient := setup(t)
		// Delete the binding behind cleanup's back, after it has been listed: the delete call then
		// returns NotFound, which - unlike a conflict - leaves nothing that needs the Role.
		k8sClient.PrependReactor("delete", "rolebindings", func(action k8stesting.Action) (bool, runtime.Object, error) {
			del, ok := action.(k8stesting.DeleteActionImpl)
			if !ok || del.Name != rbacName {
				return false, nil, nil
			}
			return true, nil, apierrors.NewNotFound(action.GetResource().GroupResource(), del.Name)
		})

		assert.NoError(t, deleteRBACsForNamespace(targetNS, k8sClient, cr))

		_, err := k8sClient.RbacV1().Roles(targetNS).Get(context.TODO(), rbacName, metav1.GetOptions{})
		assert.ErrorContains(t, err, "not found")
	})
}

// TestCleanupRBACsForNamespaceManagementOwnerLookupFails asserts that a failed owner lookup defers
// the cleanup instead of falling back to a namespace-only identity, which would delete a legacy
// RoleBinding on its subjects alone while skipping its Role.
func TestCleanupRBACsForNamespaceManagementOwnerLookupFails(t *testing.T) {
	const crNamespace = "tenant"
	const targetNS = "managed-target"

	cr := &argoproj.ArgoCD{ObjectMeta: metav1.ObjectMeta{Name: "tenant-argocd", Namespace: crNamespace}}

	// A legacy grant: both objects carry only the part-of/managed-by labels, no ownership
	// annotations, and the binding's subject is this instance's ServiceAccount.
	legacyRole := &rbacv1.Role{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "tenant-legacy-role",
			Namespace: targetNS,
			UID:       "tenant-legacy-role-uid",
			Labels: map[string]string{
				common.ArgoCDKeyPartOf:    common.ArgoCDAppName,
				common.ArgoCDKeyManagedBy: cr.Name,
			},
		},
	}
	legacyRB := &rbacv1.RoleBinding{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "tenant-legacy-rolebinding",
			Namespace: targetNS,
			UID:       "tenant-legacy-rolebinding-uid",
			Labels: map[string]string{
				common.ArgoCDKeyPartOf:    common.ArgoCDAppName,
				common.ArgoCDKeyManagedBy: cr.Name,
			},
		},
		Subjects: []rbacv1.Subject{{
			Kind:      rbacv1.ServiceAccountKind,
			Name:      cr.Name + "-argocd-application-controller",
			Namespace: crNamespace,
		}},
		RoleRef: rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "Role", Name: legacyRole.Name},
	}

	clusterSecret := argoutil.NewSecretWithSuffix(cr, "cluster")
	clusterSecret.Labels = map[string]string{common.ArgoCDSecretTypeLabel: "cluster"}
	clusterSecret.Data = map[string][]byte{
		"server":     []byte(common.ArgoCDDefaultServer),
		"namespaces": []byte(strings.Join([]string{targetNS, "other-namespace"}, ",")),
	}

	newK8sClient := func() *testclient.Clientset {
		return testclient.NewSimpleClientset(legacyRole.DeepCopy(), legacyRB.DeepCopy(), clusterSecret.DeepCopy())
	}

	sch := makeTestReconcilerScheme(argoproj.AddToScheme)

	t.Run("owner lookup error leaves every resource untouched", func(t *testing.T) {
		k8sClient := newK8sClient()
		listErr := fmt.Errorf("etcdserver: request timed out")
		cl := fake.NewClientBuilder().WithScheme(sch).WithObjects(cr.DeepCopy()).
			WithInterceptorFuncs(interceptor.Funcs{
				List: func(_ context.Context, _ client.WithWatch, list client.ObjectList, _ ...client.ListOption) error {
					if _, ok := list.(*argoproj.ArgoCDList); ok {
						return listErr
					}
					return fmt.Errorf("unexpected list call for %T", list)
				},
			}).Build()
		r := makeTestReconciler(cl, sch, k8sClient)

		err := r.cleanupRBACsForNamespaceManagement(crNamespace, targetNS, k8sClient)
		assert.ErrorContains(t, err, "failed to list Argo CD instances")
		assert.ErrorIs(t, err, listErr)

		// Nothing may be deleted on the back of an unknown owner.
		_, err = k8sClient.RbacV1().RoleBindings(targetNS).Get(context.TODO(), legacyRB.Name, metav1.GetOptions{})
		assert.NoError(t, err)
		_, err = k8sClient.RbacV1().Roles(targetNS).Get(context.TODO(), legacyRole.Name, metav1.GetOptions{})
		assert.NoError(t, err)

		// The cluster secret must still list the target namespace.
		s, err := k8sClient.CoreV1().Secrets(crNamespace).Get(context.TODO(), clusterSecret.Name, metav1.GetOptions{})
		assert.NoError(t, err)
		assert.Equal(t, strings.Join([]string{targetNS, "other-namespace"}, ","), string(s.Data["namespaces"]))
	})

	t.Run("successful lookup cleans up the whole legacy grant", func(t *testing.T) {
		k8sClient := newK8sClient()
		cl := makeTestReconcilerClient(sch, []client.Object{cr.DeepCopy()}, nil, nil)
		r := makeTestReconciler(cl, sch, k8sClient)

		assert.NoError(t, r.cleanupRBACsForNamespaceManagement(crNamespace, targetNS, k8sClient))

		// Both halves of the grant go, which is what the failed lookup could not achieve.
		_, err := k8sClient.RbacV1().RoleBindings(targetNS).Get(context.TODO(), legacyRB.Name, metav1.GetOptions{})
		assert.ErrorContains(t, err, "not found")
		_, err = k8sClient.RbacV1().Roles(targetNS).Get(context.TODO(), legacyRole.Name, metav1.GetOptions{})
		assert.ErrorContains(t, err, "not found")

		s, err := k8sClient.CoreV1().Secrets(crNamespace).Get(context.TODO(), clusterSecret.Name, metav1.GetOptions{})
		assert.NoError(t, err)
		assert.Equal(t, "other-namespace", string(s.Data["namespaces"]))
	})

}

// TestDeleteRBACsForNamespaceLegacyRoleSurvivesTransientFailure covers a legacy grant, whose Role
// can only be attributed through the RoleBinding that references it. Deleting that binding destroys
// the evidence, so a Role delete failing afterwards must not leave the Role unattributable.
func TestDeleteRBACsForNamespaceLegacyRoleSurvivesTransientFailure(t *testing.T) {
	const targetNS = "victim"

	cr := &argoproj.ArgoCD{ObjectMeta: metav1.ObjectMeta{Name: "tenant-argocd", Namespace: "tenant"}}
	legacyLabels := map[string]string{
		common.ArgoCDKeyPartOf:    common.ArgoCDAppName,
		common.ArgoCDKeyManagedBy: cr.Name,
	}

	// The legacy grant: labels only, no ownership annotations on either half.
	legacyRole := &rbacv1.Role{
		ObjectMeta: metav1.ObjectMeta{Name: "tenant-legacy-role", Namespace: targetNS, UID: "legacy-role-uid", Labels: legacyLabels},
		Rules:      []rbacv1.PolicyRule{{APIGroups: []string{""}, Resources: []string{"pods"}, Verbs: []string{"get"}}},
	}
	legacyRB := &rbacv1.RoleBinding{
		ObjectMeta: metav1.ObjectMeta{Name: "tenant-legacy-rolebinding", Namespace: targetNS, UID: "legacy-rb-uid", Labels: legacyLabels},
		Subjects: []rbacv1.Subject{{
			Kind: rbacv1.ServiceAccountKind, Name: cr.Name + "-argocd-application-controller", Namespace: cr.Namespace,
		}},
		RoleRef: rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "Role", Name: "tenant-legacy-role"},
	}

	// A grant belonging to the namespace's own Argo CD, bound to a ServiceAccount in that namespace.
	unrelatedRole := &rbacv1.Role{
		ObjectMeta: metav1.ObjectMeta{Name: "victim-argocd-role", Namespace: targetNS, UID: "victim-role-uid",
			Labels: map[string]string{common.ArgoCDKeyPartOf: common.ArgoCDAppName}},
	}
	unrelatedRB := &rbacv1.RoleBinding{
		ObjectMeta: metav1.ObjectMeta{Name: "victim-argocd-rolebinding", Namespace: targetNS, UID: "victim-rb-uid",
			Labels: map[string]string{common.ArgoCDKeyPartOf: common.ArgoCDAppName}},
		Subjects: []rbacv1.Subject{{Kind: rbacv1.ServiceAccountKind, Name: "victim-argocd-server", Namespace: targetNS}},
		RoleRef:  rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "Role", Name: "victim-argocd-role"},
	}

	// A legacy-looking Role belonging to a different instance, with no binding at all.
	otherTenantRole := &rbacv1.Role{
		ObjectMeta: metav1.ObjectMeta{Name: "other-tenant-role", Namespace: targetNS, UID: "other-role-uid",
			Labels: map[string]string{common.ArgoCDKeyPartOf: common.ArgoCDAppName, common.ArgoCDKeyManagedBy: "other-argocd"}},
	}

	newK8sClient := func() *testclient.Clientset {
		return testclient.NewSimpleClientset(
			legacyRole.DeepCopy(), legacyRB.DeepCopy(),
			unrelatedRole.DeepCopy(), unrelatedRB.DeepCopy(),
			otherTenantRole.DeepCopy(),
		)
	}

	assertUnrelatedPreserved := func(t *testing.T, k8sClient *testclient.Clientset) {
		t.Helper()
		for _, name := range []string{unrelatedRole.Name, otherTenantRole.Name} {
			_, err := k8sClient.RbacV1().Roles(targetNS).Get(context.TODO(), name, metav1.GetOptions{})
			assert.NoError(t, err, "role %s must be preserved", name)
		}
		_, err := k8sClient.RbacV1().RoleBindings(targetNS).Get(context.TODO(), unrelatedRB.Name, metav1.GetOptions{})
		assert.NoError(t, err, "role binding %s must be preserved", unrelatedRB.Name)
	}

	t.Run("retry removes the Role after a transient Role delete failure", func(t *testing.T) {
		k8sClient := newK8sClient()
		failRoleDelete := true
		k8sClient.PrependReactor("delete", "roles", func(action k8stesting.Action) (bool, runtime.Object, error) {
			if failRoleDelete {
				return true, nil, apierrors.NewServerTimeout(action.GetResource().GroupResource(), "delete", 1)
			}
			return false, nil, nil
		})

		// First pass: the binding goes, the Role delete fails and is reported.
		err := deleteRBACsForNamespace(targetNS, k8sClient, cr)
		assert.Error(t, err)

		_, err = k8sClient.RbacV1().RoleBindings(targetNS).Get(context.TODO(), legacyRB.Name, metav1.GetOptions{})
		assert.ErrorContains(t, err, "not found")

		// The Role must now carry its own ownership evidence, the binding no longer being there.
		stamped, err := k8sClient.RbacV1().Roles(targetNS).Get(context.TODO(), legacyRole.Name, metav1.GetOptions{})
		assert.NoError(t, err)
		assert.Equal(t, cr.Name, stamped.Annotations[common.AnnotationName])
		assert.Equal(t, cr.Namespace, stamped.Annotations[common.AnnotationNamespace])
		assertUnrelatedPreserved(t, k8sClient)

		// Second pass: with the binding long gone, the Role is still attributable and is removed.
		failRoleDelete = false
		assert.NoError(t, deleteRBACsForNamespace(targetNS, k8sClient, cr))

		_, err = k8sClient.RbacV1().Roles(targetNS).Get(context.TODO(), legacyRole.Name, metav1.GetOptions{})
		assert.ErrorContains(t, err, "not found")
		assertUnrelatedPreserved(t, k8sClient)
	})

	t.Run("unrelated roles are never stamped", func(t *testing.T) {
		k8sClient := newK8sClient()
		assert.NoError(t, deleteRBACsForNamespace(targetNS, k8sClient, cr))

		for _, name := range []string{unrelatedRole.Name, otherTenantRole.Name} {
			role, err := k8sClient.RbacV1().Roles(targetNS).Get(context.TODO(), name, metav1.GetOptions{})
			assert.NoError(t, err)
			assert.NotContains(t, role.Annotations, common.AnnotationName, "role %s must not be stamped", name)
			assert.NotContains(t, role.Annotations, common.AnnotationNamespace, "role %s must not be stamped", name)
		}
	})

	t.Run("a failure to record ownership keeps the binding in place", func(t *testing.T) {
		k8sClient := newK8sClient()
		k8sClient.PrependReactor("update", "roles", func(action k8stesting.Action) (bool, runtime.Object, error) {
			return true, nil, apierrors.NewServerTimeout(action.GetResource().GroupResource(), "update", 1)
		})

		err := deleteRBACsForNamespace(targetNS, k8sClient, cr)
		assert.ErrorContains(t, err, "failed to record ownership")

		// Both halves survive: destroying the binding here would strand the Role for good.
		_, err = k8sClient.RbacV1().RoleBindings(targetNS).Get(context.TODO(), legacyRB.Name, metav1.GetOptions{})
		assert.NoError(t, err)
		_, err = k8sClient.RbacV1().Roles(targetNS).Get(context.TODO(), legacyRole.Name, metav1.GetOptions{})
		assert.NoError(t, err)
		assertUnrelatedPreserved(t, k8sClient)
	})
}

// TestDeleteRBACsForNamespaceInPlaceEdit covers RBAC edited in place between the ownership check
// and the delete. Such an edit keeps the UID, so pinning the UID alone would let the delete through
// on a decision made against state that no longer exists.
func TestDeleteRBACsForNamespaceInPlaceEdit(t *testing.T) {
	const targetNS = "victim"
	const rbacName = "tenant-argocd-application-controller"

	cr := &argoproj.ArgoCD{ObjectMeta: metav1.ObjectMeta{Name: "tenant-argocd", Namespace: "tenant"}}

	setup := func(t *testing.T) *testclient.Clientset {
		t.Helper()
		role, roleBinding := newOwnedRBACForTest(cr, targetNS, rbacName)
		k8sClient := testclient.NewSimpleClientset(role, roleBinding)
		addDeletePreconditionReactor(t, k8sClient, "rolebindings")
		addDeletePreconditionReactor(t, k8sClient, "roles")
		return k8sClient
	}

	t.Run("binding that stops being ours after the check is not deleted", func(t *testing.T) {
		k8sClient := setup(t)
		// Edit the binding in place, keeping its UID, so it no longer belongs to this instance.
		edited := false
		k8sClient.PrependReactor("delete", "rolebindings", func(action k8stesting.Action) (bool, runtime.Object, error) {
			del, ok := action.(k8stesting.DeleteActionImpl)
			if !ok || del.Name != rbacName || edited {
				return false, nil, nil
			}
			edited = true
			stored, err := k8sClient.Tracker().Get(action.GetResource(), targetNS, rbacName)
			if err != nil {
				t.Fatalf("failed to read role binding: %v", err)
			}
			rb, ok := stored.(*rbacv1.RoleBinding)
			if !ok {
				t.Fatalf("unexpected object type for role binding: %T", stored)
			}
			updated := rb.DeepCopy()
			updated.ResourceVersion = "999"
			updated.Annotations[common.AnnotationName] = "other-argocd"
			updated.Annotations[common.AnnotationNamespace] = "other"
			updated.Labels[common.ArgoCDKeyManagedBy] = "other-argocd"
			updated.Subjects = []rbacv1.Subject{{
				Kind: rbacv1.ServiceAccountKind, Name: "other-argocd-argocd-application-controller", Namespace: "other",
			}}
			if err := k8sClient.Tracker().Update(action.GetResource(), updated, targetNS); err != nil {
				t.Fatalf("failed to edit role binding: %v", err)
			}
			return false, nil, nil
		})

		assert.NoError(t, deleteRBACsForNamespace(targetNS, k8sClient, cr))

		// The edited binding, and the Role it still grants, must both survive.
		rb, err := k8sClient.RbacV1().RoleBindings(targetNS).Get(context.TODO(), rbacName, metav1.GetOptions{})
		assert.NoError(t, err)
		assert.Equal(t, "other-argocd", rb.Labels[common.ArgoCDKeyManagedBy])

		_, err = k8sClient.RbacV1().Roles(targetNS).Get(context.TODO(), rbacName, metav1.GetOptions{})
		assert.NoError(t, err)
	})

	t.Run("role edited in place is re-evaluated and still removed", func(t *testing.T) {
		k8sClient := setup(t)
		// Bump the Role's resource version after it has been evaluated, so the delete loses its
		// precondition and the retry must come back for it.
		edited := false
		k8sClient.PrependReactor("delete", "roles", func(action k8stesting.Action) (bool, runtime.Object, error) {
			del, ok := action.(k8stesting.DeleteActionImpl)
			if !ok || del.Name != rbacName || edited {
				return false, nil, nil
			}
			edited = true
			stored, err := k8sClient.Tracker().Get(action.GetResource(), targetNS, rbacName)
			if err != nil {
				t.Fatalf("failed to read role: %v", err)
			}
			role, ok := stored.(*rbacv1.Role)
			if !ok {
				t.Fatalf("unexpected object type for role: %T", stored)
			}
			updated := role.DeepCopy()
			updated.ResourceVersion = "999"
			updated.Rules = append(updated.Rules, rbacv1.PolicyRule{
				APIGroups: []string{""}, Resources: []string{"configmaps"}, Verbs: []string{"get"},
			})
			if err := k8sClient.Tracker().Update(action.GetResource(), updated, targetNS); err != nil {
				t.Fatalf("failed to edit role: %v", err)
			}
			return false, nil, nil
		})

		assert.NoError(t, deleteRBACsForNamespace(targetNS, k8sClient, cr))

		assert.True(t, edited, "the role delete should have hit the injected edit")
		_, err := k8sClient.RbacV1().Roles(targetNS).Get(context.TODO(), rbacName, metav1.GetOptions{})
		assert.ErrorContains(t, err, "not found")
	})
}

// TestDeleteRBACsForNamespaceReplacedRoleAcrossRetries covers the legacy evidence recorded when a
// binding is deleted: it belongs to the Role object the binding granted, not to its name. Within a
// pass the delete precondition catches a substitution, but across passes it is rebuilt from the
// fresh list, so only the recorded candidate identity stands between a replacement and deletion.
func TestDeleteRBACsForNamespaceReplacedRoleAcrossRetries(t *testing.T) {
	const targetNS = "victim"
	const legacyRoleName = "tenant-legacy-role"

	cr := &argoproj.ArgoCD{ObjectMeta: metav1.ObjectMeta{Name: "tenant-argocd", Namespace: "tenant"}}
	ownedLabels := map[string]string{
		common.ArgoCDKeyPartOf:    common.ArgoCDAppName,
		common.ArgoCDKeyManagedBy: cr.Name,
	}
	ownedSubject := rbacv1.Subject{
		Kind: rbacv1.ServiceAccountKind, Name: cr.Name + "-argocd-application-controller", Namespace: cr.Namespace,
	}

	// A legacy Role: managed-by label only, no namespace-qualifying annotations.
	legacyRole := &rbacv1.Role{
		ObjectMeta: metav1.ObjectMeta{Name: legacyRoleName, Namespace: targetNS, UID: "legacy-role-uid", Labels: ownedLabels},
		Rules:      []rbacv1.PolicyRule{{APIGroups: []string{""}, Resources: []string{"pods"}, Verbs: []string{"get"}}},
	}
	// Binding A grants the legacy Role, and is deleted in the first pass.
	bindingA := &rbacv1.RoleBinding{
		ObjectMeta: metav1.ObjectMeta{Name: "binding-a", Namespace: targetNS, UID: "binding-a-uid", Labels: ownedLabels},
		Subjects:   []rbacv1.Subject{ownedSubject},
		RoleRef:    rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "Role", Name: legacyRoleName},
	}
	// Binding B exists only to lose its precondition and force a retry. It references a ClusterRole
	// so that it plays no part in the Role bookkeeping.
	bindingB := &rbacv1.RoleBinding{
		ObjectMeta: metav1.ObjectMeta{Name: "binding-b", Namespace: targetNS, UID: "binding-b-uid", Labels: ownedLabels},
		Subjects:   []rbacv1.Subject{ownedSubject},
		RoleRef:    rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "ClusterRole", Name: "some-cluster-role"},
	}

	k8sClient := testclient.NewSimpleClientset(legacyRole.DeepCopy(), bindingA.DeepCopy(), bindingB.DeepCopy())
	addDeletePreconditionReactor(t, k8sClient, "rolebindings")
	addDeletePreconditionReactor(t, k8sClient, "roles")

	// On the first delete of binding B, replace B so its delete conflicts and a retry begins, and
	// swap the legacy Role for a different object with the same name and labels but no annotations.
	swapped := false
	rolesResource := rbacv1.SchemeGroupVersion.WithResource("roles")
	k8sClient.PrependReactor("delete", "rolebindings", func(action k8stesting.Action) (bool, runtime.Object, error) {
		del, ok := action.(k8stesting.DeleteActionImpl)
		if !ok || del.Name != bindingB.Name || swapped {
			return false, nil, nil
		}
		swapped = true

		replacementBinding := bindingB.DeepCopy()
		replacementBinding.UID = "binding-b-replacement-uid"
		if err := k8sClient.Tracker().Update(action.GetResource(), replacementBinding, targetNS); err != nil {
			t.Fatalf("failed to replace binding B: %v", err)
		}

		replacementRole := &rbacv1.Role{
			ObjectMeta: metav1.ObjectMeta{
				Name:      legacyRoleName,
				Namespace: targetNS,
				UID:       "replacement-role-uid",
				Labels:    ownedLabels,
			},
			Rules: []rbacv1.PolicyRule{{APIGroups: []string{""}, Resources: []string{"secrets"}, Verbs: []string{"get"}}},
		}
		if err := k8sClient.Tracker().Update(rolesResource, replacementRole, targetNS); err != nil {
			t.Fatalf("failed to replace the legacy role: %v", err)
		}
		return false, nil, nil
	})

	assert.NoError(t, deleteRBACsForNamespace(targetNS, k8sClient, cr))
	assert.True(t, swapped, "the retry path under test was never exercised")

	// A different object, never proven to be ours: its predecessor's evidence must not reach it.
	surviving, err := k8sClient.RbacV1().Roles(targetNS).Get(context.TODO(), legacyRoleName, metav1.GetOptions{})
	assert.NoError(t, err, "the replacement Role must not be deleted on the strength of its name")
	assert.Equal(t, types.UID("replacement-role-uid"), surviving.UID)
}
