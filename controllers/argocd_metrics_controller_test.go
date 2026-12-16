/*
Copyright 2021.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package controllers

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	monitoringv1 "github.com/prometheus-operator/prometheus-operator/pkg/apis/monitoring/v1"
	argoapp "github.com/redhat-developer/gitops-operator/argocd-operator/api/v1beta1"
	"github.com/stretchr/testify/require"
	"gotest.tools/assert"
	is "gotest.tools/assert/cmp"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	v1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
)

func newScheme() *runtime.Scheme {
	s := scheme.Scheme
	s.AddKnownTypes(argoapp.GroupVersion, &argoapp.ArgoCD{})
	s.AddKnownTypes(corev1.SchemeGroupVersion, &corev1.Namespace{})
	s.AddKnownTypes(monitoringv1.SchemeGroupVersion, &monitoringv1.ServiceMonitor{})
	s.AddKnownTypes(monitoringv1.SchemeGroupVersion, &monitoringv1.PrometheusRule{})
	return s
}

const (
	argocdKind         = "ArgoCD"
	argoCDInstanceName = "openshift-gitops"
)

func newClient(s *runtime.Scheme, namespace, name string, disableMetrics *bool) client.Client {
	ns := corev1.Namespace{
		ObjectMeta: v1.ObjectMeta{
			Name: namespace,
		},
	}
	argocd := argoapp.ArgoCD{
		ObjectMeta: v1.ObjectMeta{
			Name:      name,
			Namespace: namespace,
		},
		Spec: argoapp.ArgoCDSpec{
			Monitoring: argoapp.ArgoCDMonitoringSpec{
				DisableMetrics: disableMetrics,
			},
		},
	}
	return fake.NewClientBuilder().WithScheme(s).WithObjects(&ns, &argocd).Build()
}

func newMetricsReconciler(t *testing.T, namespace, name string, disableMetrics *bool) ArgoCDMetricsReconciler {
	t.Helper()
	s := newScheme()
	c := newClient(s, namespace, name, disableMetrics)
	r := ArgoCDMetricsReconciler{Client: c, Scheme: s}
	return r
}

func TestReconcile_add_namespace_label(t *testing.T) {
	testCases := []struct {
		instanceName  string
		namespace     string
		expectedLabel string
	}{
		{
			instanceName:  argoCDInstanceName,
			namespace:     "openshift-gitops",
			expectedLabel: "openshift.io/cluster-monitoring",
		},
		{
			instanceName:  "instance-two",
			namespace:     "namespace-two",
			expectedLabel: "openshift.io/user-monitoring",
		},
	}
	for _, tc := range testCases {
		r := newMetricsReconciler(t, tc.namespace, tc.instanceName, nil)
		_, err := r.Reconcile(context.TODO(), newRequest(tc.namespace, tc.instanceName))
		assert.NilError(t, err)

		ns := corev1.Namespace{}
		err = r.Client.Get(context.TODO(), types.NamespacedName{Name: tc.namespace}, &ns)
		assert.NilError(t, err)
		value := ns.Labels[tc.expectedLabel]
		assert.Equal(t, value, "true")
	}
}

func TestReconcile_add_read_role(t *testing.T) {
	testCases := []struct {
		instanceName string
		namespace    string
	}{
		{
			instanceName: argoCDInstanceName,
			namespace:    "openshift-gitops",
		},
		{
			instanceName: "instance-two",
			namespace:    "namespace-two",
		},
	}
	for _, tc := range testCases {
		r := newMetricsReconciler(t, tc.namespace, tc.instanceName, nil)
		_, err := r.Reconcile(context.TODO(), newRequest(tc.namespace, tc.instanceName))
		assert.NilError(t, err)

		role := rbacv1.Role{}
		readRoleName := fmt.Sprintf("%s-read", tc.namespace)
		err = r.Client.Get(context.TODO(), types.NamespacedName{Name: readRoleName, Namespace: tc.namespace}, &role)
		assert.NilError(t, err)

		assert.Assert(t, is.Len(role.OwnerReferences, 1))
		assert.Equal(t, role.OwnerReferences[0].Kind, argocdKind)
		assert.Equal(t, role.OwnerReferences[0].Name, tc.instanceName)

		assert.Equal(t, len(role.Rules), 1)
		assert.Equal(t, role.Rules[0].APIGroups[0], "")

		assert.Assert(t, is.Len(role.Rules[0].Resources, 3))
		assert.Assert(t, is.Contains(role.Rules[0].Resources, "endpoints"))
		assert.Assert(t, is.Contains(role.Rules[0].Resources, "pods"))
		assert.Assert(t, is.Contains(role.Rules[0].Resources, "services"))

		assert.Assert(t, is.Len(role.Rules[0].Verbs, 3))
		assert.Assert(t, is.Contains(role.Rules[0].Verbs, "get"))
		assert.Assert(t, is.Contains(role.Rules[0].Verbs, "list"))
		assert.Assert(t, is.Contains(role.Rules[0].Verbs, "watch"))
	}
}

func TestReconcile_add_read_role_binding(t *testing.T) {
	testCases := []struct {
		instanceName string
		namespace    string
	}{
		{
			instanceName: argoCDInstanceName,
			namespace:    "openshift-gitops",
		},
		{
			instanceName: "instance-two",
			namespace:    "namespace-two",
		},
	}
	for _, tc := range testCases {
		r := newMetricsReconciler(t, tc.namespace, tc.instanceName, nil)
		_, err := r.Reconcile(context.TODO(), newRequest(tc.namespace, tc.instanceName))
		assert.NilError(t, err)

		roleBinding := rbacv1.RoleBinding{}
		err = r.Client.Get(context.TODO(),
			types.NamespacedName{Name: fmt.Sprintf("%s-prometheus-k8s-read-binding", tc.namespace), Namespace: tc.namespace},
			&roleBinding)
		assert.NilError(t, err)

		assert.Assert(t, is.Len(roleBinding.OwnerReferences, 1))
		assert.Equal(t, roleBinding.OwnerReferences[0].Kind, argocdKind)
		assert.Equal(t, roleBinding.OwnerReferences[0].Name, tc.instanceName)

		readRoleName := fmt.Sprintf("%s-read", tc.namespace)
		assert.Equal(t, roleBinding.RoleRef, rbacv1.RoleRef{
			APIGroup: "rbac.authorization.k8s.io",
			Kind:     "Role",
			Name:     readRoleName,
		},
		)
		assert.Equal(t, roleBinding.Subjects[0], rbacv1.Subject{
			Kind:      "ServiceAccount",
			Name:      "prometheus-k8s",
			Namespace: "openshift-monitoring",
		})
	}
}

func TestReconcile_add_service_monitors(t *testing.T) {
	testCases := []struct {
		instanceName string
		namespace    string
	}{
		{
			instanceName: argoCDInstanceName,
			namespace:    "openshift-gitops",
		},
		{
			instanceName: "instance-two",
			namespace:    "namespace-two",
		},
	}
	for _, tc := range testCases {
		r := newMetricsReconciler(t, tc.namespace, tc.instanceName, nil)
		_, err := r.Reconcile(context.TODO(), newRequest(tc.namespace, tc.instanceName))
		assert.NilError(t, err)

		serviceMonitor := monitoringv1.ServiceMonitor{}
		serviceMonitorName := tc.instanceName
		matchLabel := fmt.Sprintf("%s-metrics", serviceMonitorName)
		err = r.Client.Get(context.TODO(), types.NamespacedName{Name: serviceMonitorName, Namespace: tc.namespace}, &serviceMonitor)
		assert.NilError(t, err)
		assert.Assert(t, is.Len(serviceMonitor.OwnerReferences, 1))
		assert.Equal(t, serviceMonitor.OwnerReferences[0].Kind, argocdKind)
		assert.Equal(t, serviceMonitor.OwnerReferences[0].Name, tc.instanceName)
		assert.Equal(t, len(serviceMonitor.Labels), 1)
		assert.Equal(t, serviceMonitor.Labels["release"], "prometheus-operator")
		assert.Equal(t, len(serviceMonitor.Spec.Selector.MatchLabels), 1)
		assert.Equal(t, serviceMonitor.Spec.Selector.MatchLabels["app.kubernetes.io/name"], matchLabel)
		assert.Equal(t, len(serviceMonitor.Spec.Endpoints), 1)
		assert.Equal(t, serviceMonitor.Spec.Endpoints[0].Port, "metrics")

		serviceMonitor = monitoringv1.ServiceMonitor{}
		serviceMonitorName = fmt.Sprintf("%s-server", tc.instanceName)
		matchLabel = fmt.Sprintf("%s-metrics", serviceMonitorName)
		err = r.Client.Get(context.TODO(), types.NamespacedName{Name: serviceMonitorName, Namespace: tc.namespace}, &serviceMonitor)
		assert.NilError(t, err)
		assert.Assert(t, is.Len(serviceMonitor.OwnerReferences, 1))
		assert.Equal(t, serviceMonitor.OwnerReferences[0].Kind, argocdKind)
		assert.Equal(t, serviceMonitor.OwnerReferences[0].Name, tc.instanceName)
		assert.Equal(t, len(serviceMonitor.Labels), 1)
		assert.Equal(t, serviceMonitor.Labels["release"], "prometheus-operator")
		assert.Equal(t, len(serviceMonitor.Spec.Selector.MatchLabels), 1)
		assert.Equal(t, serviceMonitor.Spec.Selector.MatchLabels["app.kubernetes.io/name"], matchLabel)
		assert.Equal(t, len(serviceMonitor.Spec.Endpoints), 1)
		assert.Equal(t, serviceMonitor.Spec.Endpoints[0].Port, "metrics")

		serviceMonitor = monitoringv1.ServiceMonitor{}
		serviceMonitorName = fmt.Sprintf("%s-repo-server", tc.instanceName)
		matchLabel = serviceMonitorName
		err = r.Client.Get(context.TODO(), types.NamespacedName{Name: serviceMonitorName, Namespace: tc.namespace}, &serviceMonitor)
		assert.NilError(t, err)
		assert.Assert(t, is.Len(serviceMonitor.OwnerReferences, 1))
		assert.Equal(t, serviceMonitor.OwnerReferences[0].Kind, argocdKind)
		assert.Equal(t, serviceMonitor.OwnerReferences[0].Name, tc.instanceName)
		assert.Equal(t, len(serviceMonitor.Labels), 1)
		assert.Equal(t, serviceMonitor.Labels["release"], "prometheus-operator")
		assert.Equal(t, len(serviceMonitor.Spec.Selector.MatchLabels), 1)
		assert.Equal(t, serviceMonitor.Spec.Selector.MatchLabels["app.kubernetes.io/name"], matchLabel)
		assert.Equal(t, len(serviceMonitor.Spec.Endpoints), 1)
		assert.Equal(t, serviceMonitor.Spec.Endpoints[0].Port, "metrics")
	}
}

func TestApplicationSetServiceMonitorLifecycle(t *testing.T) {
	ctx := context.Background()
	r := newMetricsReconciler(t, "test", "argo", nil)
	req := newRequest("test", "argo")
	cr := &argoapp.ArgoCD{}
	require.NoError(t, r.Client.Get(ctx, req.NamespacedName, cr))
	cr.UID = "argo-uid"
	key := types.NamespacedName{Namespace: cr.Namespace, Name: "argo-applicationset-controller"}

	reconcile := func(appSet *argoapp.ArgoCDApplicationSet, disableMetrics *bool, want bool) {
		t.Helper()
		cr.Spec.ApplicationSet = appSet
		cr.Spec.Monitoring.DisableMetrics = disableMetrics
		require.NoError(t, r.Client.Update(ctx, cr))
		_, err := r.Reconcile(ctx, req)
		require.NoError(t, err)
		sm := &monitoringv1.ServiceMonitor{}
		err = r.Client.Get(ctx, key, sm)
		if !want {
			require.True(t, apierrors.IsNotFound(err), "expected no ApplicationSet monitor, got %v", err)
			return
		}
		require.NoError(t, err)
		require.True(t, v1.IsControlledBy(sm, cr))
		require.Equal(t, map[string]string{"app.kubernetes.io/name": key.Name}, sm.Spec.Selector.MatchLabels)
		require.Equal(t, []monitoringv1.Endpoint{{Port: "metrics"}}, sm.Spec.Endpoints)
	}

	enabled := &argoapp.ArgoCDApplicationSet{Enabled: new(true)}
	reconcile(nil, nil, false)
	reconcile(&argoapp.ArgoCDApplicationSet{}, nil, true)
	reconcile(enabled, new(false), true)
	reconcile(&argoapp.ArgoCDApplicationSet{Enabled: new(false)}, nil, false)
	for _, name := range []string{"argo", "argo-server", "argo-repo-server"} {
		require.NoError(t, r.Client.Get(ctx, types.NamespacedName{Namespace: cr.Namespace, Name: name}, &monitoringv1.ServiceMonitor{}))
	}
	reconcile(enabled, nil, true)
	reconcile(nil, nil, false)
	reconcile(enabled, nil, true)

	// Cleanup must still work if the monitoring label was removed separately.
	ns := &corev1.Namespace{}
	require.NoError(t, r.Client.Get(ctx, types.NamespacedName{Name: cr.Namespace}, ns))
	delete(ns.Labels, "openshift.io/user-monitoring")
	require.NoError(t, r.Client.Update(ctx, ns))
	reconcile(enabled, new(true), false)
	reconcile(enabled, new(false), true)

	// Simulate an upgrade with the three existing monitors and an unchanged CR.
	require.NoError(t, r.Client.Delete(ctx, &monitoringv1.ServiceMonitor{ObjectMeta: v1.ObjectMeta{Name: key.Name, Namespace: key.Namespace}}))
	_, err := r.Reconcile(ctx, req)
	require.NoError(t, err)
	require.NoError(t, r.Client.Get(ctx, key, &monitoringv1.ServiceMonitor{}))
}

func TestApplicationSetServiceMonitorCreationFailure(t *testing.T) {
	ctx := context.Background()
	ns := &corev1.Namespace{ObjectMeta: v1.ObjectMeta{Name: "test"}}
	cr := &argoapp.ArgoCD{
		ObjectMeta: v1.ObjectMeta{Name: "argo", Namespace: ns.Name, UID: "argo-uid"},
		Spec:       argoapp.ArgoCDSpec{ApplicationSet: &argoapp.ArgoCDApplicationSet{}},
	}
	createErr := errors.New("ApplicationSet ServiceMonitor creation denied")
	scheme := newScheme()
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(ns, cr).
		WithInterceptorFuncs(interceptor.Funcs{
			Create: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
				if sm, ok := obj.(*monitoringv1.ServiceMonitor); ok && sm.Name == "argo-applicationset-controller" {
					return createErr
				}
				return c.Create(ctx, obj, opts...)
			},
		}).Build()
	r := ArgoCDMetricsReconciler{Client: c, Scheme: scheme}

	_, err := r.Reconcile(ctx, newRequest(ns.Name, cr.Name))
	require.ErrorIs(t, err, createErr)

	// The optional monitor's failure must not prevent the existing monitoring setup.
	for _, name := range []string{"argo", "argo-server", "argo-repo-server"} {
		require.NoError(t, c.Get(ctx, client.ObjectKey{Namespace: ns.Name, Name: name}, &monitoringv1.ServiceMonitor{}))
	}
	require.NoError(t, c.Get(ctx, client.ObjectKey{Name: ns.Name}, ns))
	require.Equal(t, "true", ns.Labels["openshift.io/user-monitoring"])
	require.NoError(t, c.Get(ctx, client.ObjectKey{Namespace: ns.Name, Name: "test-read"}, &rbacv1.Role{}))
	require.NoError(t, c.Get(ctx, client.ObjectKey{Namespace: ns.Name, Name: "test-prometheus-k8s-read-binding"}, &rbacv1.RoleBinding{}))
	for _, name := range []string{alertRuleName, syncLoopAlertRuleName} {
		require.NoError(t, c.Get(ctx, client.ObjectKey{Namespace: ns.Name, Name: name}, &monitoringv1.PrometheusRule{}))
	}
}

func TestApplicationSetServiceMonitorPreservesExistingMonitor(t *testing.T) {
	for _, owned := range []bool{false, true} {
		t.Run(fmt.Sprintf("otherController=%t", owned), func(t *testing.T) {
			ctx := context.Background()
			r := newMetricsReconciler(t, "test", "argo", nil)
			req := newRequest("test", "argo")
			cr := &argoapp.ArgoCD{}
			require.NoError(t, r.Client.Get(ctx, req.NamespacedName, cr))
			cr.UID = "argo-uid"
			cr.Spec.ApplicationSet = &argoapp.ArgoCDApplicationSet{}
			sm := newServiceMonitor("test", "argo-applicationset-controller", "custom-selector")
			if owned {
				sm.OwnerReferences = []v1.OwnerReference{{UID: "other-uid", Controller: new(true)}}
			}
			require.NoError(t, r.Client.Create(ctx, sm))
			for _, disabled := range []bool{false, true} {
				cr.Spec.Monitoring.DisableMetrics = &disabled
				require.NoError(t, r.Client.Update(ctx, cr))
				_, err := r.Reconcile(ctx, req)
				require.NoError(t, err)
				got := &monitoringv1.ServiceMonitor{}
				require.NoError(t, r.Client.Get(ctx, client.ObjectKeyFromObject(sm), got))
				require.Equal(t, sm.OwnerReferences, got.OwnerReferences)
				require.Equal(t, sm.Spec, got.Spec)
			}
		})
	}
}

func TestReconcile_remove_service_monitors(t *testing.T) {
	testCases := []struct {
		instanceName string
		namespace    string
	}{
		{
			instanceName: argoCDInstanceName,
			namespace:    "openshift-gitops",
		},
		{
			instanceName: "instance-two",
			namespace:    "namespace-two",
		},
	}
	flagPtr := true
	for _, tc := range testCases {
		r := newMetricsReconciler(t, tc.namespace, tc.instanceName, &flagPtr)
		_, err := r.Reconcile(context.TODO(), newRequest(tc.namespace, tc.instanceName))
		assert.NilError(t, err)

		serviceMonitor := monitoringv1.ServiceMonitor{}
		serviceMonitorName := tc.instanceName

		err = r.Client.Get(context.TODO(), types.NamespacedName{Name: serviceMonitorName, Namespace: tc.namespace}, &serviceMonitor)
		assert.Error(t, err, err.Error())

		serviceMonitor = monitoringv1.ServiceMonitor{}
		serviceMonitorName = fmt.Sprintf("%s-server", tc.instanceName)

		err = r.Client.Get(context.TODO(), types.NamespacedName{Name: serviceMonitorName, Namespace: tc.namespace}, &serviceMonitor)
		assert.Error(t, err, err.Error())

		serviceMonitor = monitoringv1.ServiceMonitor{}
		serviceMonitorName = fmt.Sprintf("%s-repo-server", tc.instanceName)

		err = r.Client.Get(context.TODO(), types.NamespacedName{Name: serviceMonitorName, Namespace: tc.namespace}, &serviceMonitor)
		assert.Error(t, err, err.Error())
	}
}

func TestReconciler_add_prometheus_rule(t *testing.T) {
	testCases := []struct {
		instanceName string
		namespace    string
	}{
		{
			instanceName: argoCDInstanceName,
			namespace:    "openshift-gitops",
		},
		{
			instanceName: "instance-two",
			namespace:    "namespace-two",
		},
	}
	flagPtr := false
	for _, tc := range testCases {
		r := newMetricsReconciler(t, tc.namespace, tc.instanceName, &flagPtr)
		_, err := r.Reconcile(context.TODO(), newRequest(tc.namespace, tc.instanceName))
		assert.NilError(t, err)

		rule := monitoringv1.PrometheusRule{}
		err = r.Client.Get(context.TODO(), types.NamespacedName{Name: "gitops-operator-argocd-alerts", Namespace: tc.namespace}, &rule)
		assert.NilError(t, err)

		assert.Assert(t, is.Len(rule.OwnerReferences, 1))
		assert.Equal(t, rule.OwnerReferences[0].Kind, argocdKind)
		assert.Equal(t, rule.OwnerReferences[0].Name, tc.instanceName)

		assert.Equal(t, rule.Spec.Groups[0].Rules[0].Alert, "ArgoCDSyncAlert")
		assert.Assert(t, rule.Spec.Groups[0].Rules[0].Annotations["summary"] != "")
		assert.Assert(t, rule.Spec.Groups[0].Rules[0].Annotations["description"] != "")
		assert.Assert(t, rule.Spec.Groups[0].Rules[0].Labels["severity"] != "")
		assert.Equal(t, string(*rule.Spec.Groups[0].Rules[0].For), "5m")
		expr := fmt.Sprintf("argocd_app_info{namespace=\"%s\",sync_status=\"OutOfSync\"} > 0", tc.namespace)
		assert.Equal(t, rule.Spec.Groups[0].Rules[0].Expr.StrVal, expr)
	}
}

func TestReconciler_add_sync_loop_prometheus_rule(t *testing.T) {
	testCases := []struct {
		instanceName string
		namespace    string
	}{
		{
			instanceName: argoCDInstanceName,
			namespace:    "openshift-gitops",
		},
		{
			instanceName: "instance-two",
			namespace:    "namespace-two",
		},
	}
	flagPtr := false
	for _, tc := range testCases {
		r := newMetricsReconciler(t, tc.namespace, tc.instanceName, &flagPtr)
		_, err := r.Reconcile(t.Context(), newRequest(tc.namespace, tc.instanceName))
		require.NoError(t, err)

		rule := monitoringv1.PrometheusRule{}
		err = r.Client.Get(t.Context(), types.NamespacedName{Name: syncLoopAlertRuleName, Namespace: tc.namespace}, &rule)
		require.NoError(t, err)

		assert.Assert(t, is.Len(rule.OwnerReferences, 1))
		assert.Equal(t, rule.OwnerReferences[0].Kind, argocdKind)
		assert.Equal(t, rule.OwnerReferences[0].Name, tc.instanceName)

		assert.Equal(t, rule.Spec.Groups[0].Name, "GitOpsOperatorArgoCDSyncLoop")
		assert.Assert(t, is.Len(rule.Spec.Groups[0].Rules, 4))

		recordRule := rule.Spec.Groups[0].Rules[0]
		assert.Equal(t, recordRule.Record, "gitops:argocd_app_sync:rate10m")
		assert.Equal(t, recordRule.Expr.StrVal,
			fmt.Sprintf(`sum by (name, namespace) (rate(argocd_app_sync_total{namespace="%s"}[10m]))`, tc.namespace))

		failureRecordRule := rule.Spec.Groups[0].Rules[1]
		assert.Equal(t, failureRecordRule.Record, "gitops:argocd_app_sync_failed:rate10m")
		assert.Equal(t, failureRecordRule.Expr.StrVal,
			fmt.Sprintf(`sum by (name, namespace) (rate(argocd_app_sync_total{namespace="%s",phase=~"Error|Failed"}[10m]))`, tc.namespace))

		loop := rule.Spec.Groups[0].Rules[2]
		assert.Equal(t, loop.Alert, "ArgoCDAppSyncLoop")
		assert.Equal(t, string(*loop.For), "20m")
		assert.Equal(t, loop.Labels["severity"], "warning")
		assert.Equal(t, loop.Expr.StrVal,
			fmt.Sprintf(`gitops:argocd_app_sync:rate10m{namespace="%s"} > 0.01`, tc.namespace))
		assert.Assert(t, loop.Annotations["summary"] != "")
		assert.Assert(t, loop.Annotations["description"] != "")

		failureLoop := rule.Spec.Groups[0].Rules[3]
		assert.Equal(t, failureLoop.Alert, "ArgoCDAppSyncFailureLoop")
		assert.Equal(t, string(*failureLoop.For), "15m")
		assert.Equal(t, failureLoop.Labels["severity"], "warning")
		assert.Equal(t, failureLoop.Expr.StrVal,
			fmt.Sprintf(`gitops:argocd_app_sync_failed:rate10m{namespace="%s"} > 0.005`, tc.namespace))
		assert.Assert(t, failureLoop.Annotations["summary"] != "")
		assert.Assert(t, failureLoop.Annotations["description"] != "")
	}
}

func TestReconcile_remove_prometheus_rules(t *testing.T) {
	testCases := []struct {
		instanceName string
		namespace    string
	}{
		{
			instanceName: argoCDInstanceName,
			namespace:    "openshift-gitops",
		},
		{
			instanceName: "instance-two",
			namespace:    "namespace-two",
		},
	}

	for _, tc := range testCases {
		r := newMetricsReconciler(t, tc.namespace, tc.instanceName, new(false))
		request := newRequest(tc.namespace, tc.instanceName)

		_, err := r.Reconcile(t.Context(), request)
		require.NoError(t, err)

		argocd := &argoapp.ArgoCD{}
		err = r.Client.Get(t.Context(), request.NamespacedName, argocd)
		require.NoError(t, err)
		argocd.Spec.Monitoring.DisableMetrics = new(true)
		err = r.Client.Update(t.Context(), argocd)
		require.NoError(t, err)

		_, err = r.Reconcile(t.Context(), request)
		require.NoError(t, err)

		for _, name := range []string{alertRuleName, syncLoopAlertRuleName} {
			rule := &monitoringv1.PrometheusRule{}
			err = r.Client.Get(t.Context(), types.NamespacedName{Name: name, Namespace: tc.namespace}, rule)
			assert.Assert(t, apierrors.IsNotFound(err))
		}
	}
}

func TestReconciler_add_dashboard(t *testing.T) {

	// Need to create openshift-config-managed namespace for dashboards
	ns := corev1.Namespace{
		ObjectMeta: v1.ObjectMeta{
			Name: dashboardNamespace,
		},
	}

	// Need to create one configmap to test update existing versus create
	cm := corev1.ConfigMap{
		ObjectMeta: v1.ObjectMeta{
			Name:      "gitops-overview",
			Namespace: dashboardNamespace,
		},
	}

	testCases := []struct {
		instanceName string
		namespace    string
	}{
		{
			instanceName: argoCDInstanceName,
			namespace:    "openshift-gitops",
		},
	}
	for _, tc := range testCases {
		r := newMetricsReconciler(t, tc.namespace, tc.instanceName, nil)
		// Create dashboard namespace
		err := r.Client.Create(context.TODO(), &ns)
		assert.NilError(t, err)
		// Create update test dashboard
		err = r.Client.Create(context.TODO(), &cm)
		assert.NilError(t, err)

		_, err = r.Reconcile(context.TODO(), newRequest(tc.namespace, tc.instanceName))
		assert.NilError(t, err)

		entries, err := dashboards.ReadDir(dashboardFolder)
		assert.NilError(t, err)

		for _, entry := range entries {
			name := strings.TrimSuffix(entry.Name(), filepath.Ext(entry.Name()))
			content, err := dashboards.ReadFile(dashboardFolder + "/" + entry.Name())
			assert.NilError(t, err)

			dashboard := &corev1.ConfigMap{}
			err = r.Client.Get(context.TODO(), types.NamespacedName{Name: name, Namespace: dashboardNamespace}, dashboard)
			assert.NilError(t, err)

			assert.Assert(t, dashboard.Labels["console.openshift.io/dashboard"] == "true")
			assert.Assert(t, dashboard.Data[entry.Name()] == string(content))
		}
	}
}
