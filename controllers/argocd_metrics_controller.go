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
	"embed"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/go-logr/logr"
	monitoringv1 "github.com/prometheus-operator/prometheus-operator/pkg/apis/monitoring/v1"
	argoapp "github.com/redhat-developer/gitops-operator/argocd-operator/api/v1beta1"
	"github.com/redhat-developer/gitops-operator/argocd-operator/common"
	argocdutil "github.com/redhat-developer/gitops-operator/argocd-operator/controllers/argoutil"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	"k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/utils/ptr"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	logf "sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
)

const (
	readRoleNameFormat        = "%s-read"
	readRoleBindingNameFormat = "%s-prometheus-k8s-read-binding"
	alertRuleName             = "gitops-operator-argocd-alerts"
	// Use a separate rule so upgrades install the sync-loop alerts.
	syncLoopAlertRuleName      = "gitops-operator-argocd-sync-loop-alerts"
	dashboardNamespace         = "openshift-config-managed"
	dashboardFolder            = "dashboards"
	operatorMetricsServiceName = "openshift-gitops-operator-metrics-service"
	operatorMetricsMonitorName = "openshift-gitops-operator-metrics-monitor"
)

type ArgoCDMetricsReconciler struct {
	// This client, initialized using mgr.Client() above, is a split client
	// that reads objects from the cache and writes to the apiserver
	Client client.Client
	Scheme *runtime.Scheme
}

// embed json dashboards
var (
	//go:embed dashboards
	dashboards embed.FS
)

// blank assignment to verify that ReconcileArgoCDRoute implements reconcile.Reconciler
var _ reconcile.Reconciler = &ArgoCDMetricsReconciler{}

// SetupWithManager sets up the controller with the Manager.
func (r *ArgoCDMetricsReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(&argoapp.ArgoCD{}).
		Complete(r)
}

//+kubebuilder:rbac:groups=monitoring.coreos.com,resources=prometheuses;prometheusrules;servicemonitors,verbs=get;list;watch;create;delete;patch;update

func (r *ArgoCDMetricsReconciler) Reconcile(ctx context.Context, request reconcile.Request) (reconcile.Result, error) {
	var logs = logf.Log.WithName("controller_argocd_metrics")
	reqLogger := logs.WithValues("Request.Namespace", request.Namespace, "Request.Name", request.Name)
	reqLogger.Info("Reconciling ArgoCD Metrics")

	namespace := corev1.Namespace{}
	err := r.Client.Get(ctx, types.NamespacedName{Name: request.Namespace}, &namespace)
	if err != nil {
		if errors.IsNotFound(err) {
			// Namespace not found, could have been deleted after reconcile request.
			// Owned objects are automatically garbage collected. For additional cleanup logic use finalizers.
			// Return and don't requeue
			return reconcile.Result{}, nil
		}
		reqLogger.Error(err, "Error getting namespace",
			"Namespace", request.Namespace)
		return reconcile.Result{}, err
	}

	argocd := &argoapp.ArgoCD{}
	err = r.Client.Get(ctx, types.NamespacedName{Name: request.Name, Namespace: request.Namespace}, argocd)
	if err != nil {
		if errors.IsNotFound(err) {
			// ArgoCD not found, could have been deleted after reconcile request.
			// Owned objects are automatically garbage collected. For additional cleanup logic use finalizers.
			// Return and don't requeue
			return reconcile.Result{}, nil
		}
		reqLogger.Error(err, "Error getting ArgoCD instsance")
		return reconcile.Result{}, err
	}

	const clusterMonitoringLabel = "openshift.io/cluster-monitoring"
	const userDefinedMonitoringLabel = "openshift.io/user-monitoring"
	var labelVal, monitoringLabel string
	var exists bool
	if strings.HasPrefix(namespace.Name, "openshift-") {
		labelVal, exists = namespace.Labels[clusterMonitoringLabel]
		monitoringLabel = clusterMonitoringLabel
	} else {
		labelVal, exists = namespace.Labels[userDefinedMonitoringLabel]
		monitoringLabel = userDefinedMonitoringLabel
	}

	metricsEnabled := argocd.Spec.Monitoring.DisableMetrics == nil || !*argocd.Spec.Monitoring.DisableMetrics
	if metricsEnabled {
		if !exists || labelVal != "true" {
			if namespace.Labels == nil {
				namespace.Labels = make(map[string]string)
			}
			namespace.Labels[monitoringLabel] = "true"
			err = r.Client.Update(ctx, &namespace)
			if err != nil {
				reqLogger.Error(err, "Error updating namespace",
					"Namespace", namespace.Name)
				return reconcile.Result{}, err
			}
		}

		// Create role to grant read permission to the openshift metrics stack
		err = r.createReadRoleIfAbsent(request.Namespace, argocd, reqLogger)
		if err != nil {
			return reconcile.Result{}, err
		}

		// Create role binding to grant read permission to the openshift metrics stack
		err = r.createReadRoleBindingIfAbsent(request.Namespace, argocd, reqLogger)
		if err != nil {
			return reconcile.Result{}, err
		}

		// Create ServiceMonitor for ArgoCD application metrics
		serviceMonitorLabel := fmt.Sprintf("%s-metrics", request.Name)
		serviceMonitorName := request.Name
		err = r.createServiceMonitorIfAbsent(request.Namespace, argocd, serviceMonitorName, serviceMonitorLabel, reqLogger)
		if err != nil {
			return reconcile.Result{}, err
		}

		// Create ServiceMonitor for ArgoCD API server metrics
		serviceMonitorLabel = fmt.Sprintf("%s-server-metrics", request.Name)
		serviceMonitorName = fmt.Sprintf("%s-server", request.Name)
		err = r.createServiceMonitorIfAbsent(request.Namespace, argocd, serviceMonitorName, serviceMonitorLabel, reqLogger)
		if err != nil {
			return reconcile.Result{}, err
		}

		// Create ServiceMonitor for ArgoCD repo server metrics
		serviceMonitorLabel = fmt.Sprintf("%s-repo-server", request.Name)
		serviceMonitorName = fmt.Sprintf("%s-repo-server", request.Name)
		err = r.createServiceMonitorIfAbsent(request.Namespace, argocd, serviceMonitorName, serviceMonitorLabel, reqLogger)
		if err != nil {
			return reconcile.Result{}, err
		}

		// Create alert rule
		err = r.createPrometheusRulesIfAbsent(request.Namespace, argocd, reqLogger)
		if err != nil {
			return reconcile.Result{}, err
		}

		err = r.reconcileDashboards(reqLogger)
		if err != nil {
			return reconcile.Result{}, err
		}

		err = r.reconcileOperatorMetricsServiceMonitor(reqLogger)
		if err != nil {
			return reconcile.Result{}, err
		}
	} else {
		if exists {
			namespace.Labels[monitoringLabel] = "false"
			err = r.Client.Update(ctx, &namespace)
			if err != nil {
				reqLogger.Error(err, "Error updating namespace",
					"Namespace", namespace.Name)
				return reconcile.Result{}, err
			}

			// Delete role to grant read permission to the openshift metrics stack
			err = r.Client.Delete(context.TODO(), &rbacv1.Role{ObjectMeta: metav1.ObjectMeta{Namespace: request.Namespace, Name: fmt.Sprintf(readRoleNameFormat, request.Namespace)}})
			if err != nil {
				if !errors.IsNotFound(err) {
					reqLogger.Error(err, "Error deleting role in ",
						"Namespace", request.Namespace)
					return reconcile.Result{}, err
				}
			}

			// Delete role binding to grant read permission to the openshift metrics stack
			err = r.Client.Delete(context.TODO(), &rbacv1.RoleBinding{ObjectMeta: metav1.ObjectMeta{Namespace: request.Namespace, Name: fmt.Sprintf(readRoleBindingNameFormat, request.Namespace)}})
			if err != nil {
				if !errors.IsNotFound(err) {
					reqLogger.Error(err, "Error deleting rolebinding in ",
						"Namespace", request.Namespace)
					return reconcile.Result{}, err
				}
			}

			// Delete ServiceMonitor for ArgoCD application metrics
			serviceMonitorName := request.Name
			err = r.deleteServiceMonitor(serviceMonitorName, request.Namespace, reqLogger)
			if err != nil {
				return reconcile.Result{}, err
			}

			// Delete ServiceMonitor for ArgoCD API server metrics
			serviceMonitorName = fmt.Sprintf("%s-server", request.Name)
			err = r.deleteServiceMonitor(serviceMonitorName, request.Namespace, reqLogger)
			if err != nil {
				return reconcile.Result{}, err
			}

			// Delete ServiceMonitor for ArgoCD repo server metrics
			serviceMonitorName = fmt.Sprintf("%s-repo-server", request.Name)
			err = r.deleteServiceMonitor(serviceMonitorName, request.Namespace, reqLogger)
			if err != nil {
				return reconcile.Result{}, err
			}

			// Delete alert rules
			for _, name := range []string{alertRuleName, syncLoopAlertRuleName} {
				err = r.Client.Delete(context.TODO(), &monitoringv1.PrometheusRule{ObjectMeta: metav1.ObjectMeta{Namespace: request.Namespace, Name: name}})
				if err != nil {
					if !errors.IsNotFound(err) {
						reqLogger.Error(err, "Error deleting prometheus rule",
							"Namespace", request.Namespace, "Name", name)
						return reconcile.Result{}, err
					}
				}
			}

		}
	}

	// Reconcile the optional monitor last so a failure cannot block the existing monitoring resources.
	return reconcile.Result{}, r.reconcileApplicationSetServiceMonitor(ctx, argocd, metricsEnabled, reqLogger)
}

func (r *ArgoCDMetricsReconciler) createReadRoleIfAbsent(namespace string, argocd *argoapp.ArgoCD, reqLogger logr.Logger) error {
	readRole := newReadRole(namespace)
	existingReadRole := &rbacv1.Role{}
	err := r.Client.Get(context.TODO(), types.NamespacedName{Name: readRole.Name, Namespace: readRole.Namespace}, existingReadRole)
	if err == nil {
		reqLogger.Info("Read role already exists",
			"Namespace", readRole.Namespace, "Name", readRole.Name)
		return nil
	}
	if errors.IsNotFound(err) {
		reqLogger.Info("Creating new read role",
			"Namespace", readRole.Namespace, "Name", readRole.Name)

		// Set the ArgoCD instance as the owner and controller
		if err := controllerutil.SetControllerReference(argocd, readRole, r.Scheme); err != nil {
			reqLogger.Error(err, "Error setting read role owner ref",
				"Namespace", readRole.Namespace, "Name", readRole.Name, "ArgoCD Name", argocd.Name)
			return err
		}

		err = r.Client.Create(context.TODO(), readRole)
		if err != nil {
			reqLogger.Error(err, "Error creating a new read role",
				"Namespace", readRole.Namespace, "Name", readRole.Name)
			return err
		}

		return nil
	}
	reqLogger.Info("Error querying for read role",
		"Name", readRole.Name, "Namespace", readRole.Namespace)
	return err
}

func (r *ArgoCDMetricsReconciler) createReadRoleBindingIfAbsent(namespace string, argocd *argoapp.ArgoCD, reqLogger logr.Logger) error {
	readRoleBinding := newReadRoleBinding(namespace)
	existingReadRoleBinding := &rbacv1.RoleBinding{}
	err := r.Client.Get(context.TODO(), types.NamespacedName{Name: readRoleBinding.Name, Namespace: readRoleBinding.Namespace}, existingReadRoleBinding)
	if err == nil {
		reqLogger.Info("Read role binding already exists",
			"Namespace", readRoleBinding.Namespace, "Name", readRoleBinding.Name)
		return nil
	}
	if errors.IsNotFound(err) {
		reqLogger.Info("Creating new read role binding",
			"Namespace", readRoleBinding.Namespace, "Name", readRoleBinding.Name)

		// Set the ArgoCD instance as the owner and controller
		if err := controllerutil.SetControllerReference(argocd, readRoleBinding, r.Scheme); err != nil {
			reqLogger.Error(err, "Error setting read role owner ref",
				"Namespace", readRoleBinding.Namespace, "Name", readRoleBinding.Name, "ArgoCD Name", argocd.Name)
			return err
		}

		err = r.Client.Create(context.TODO(), readRoleBinding)
		if err != nil {
			reqLogger.Error(err, "Error creating a new read role binding",
				"Namespace", readRoleBinding.Namespace, "Name", readRoleBinding.Name)
			return err
		}

		return nil
	}
	reqLogger.Error(err, "Error querying for read role binding",
		"Name", readRoleBinding.Name, "Namespace", readRoleBinding.Namespace)
	return err
}

func (r *ArgoCDMetricsReconciler) reconcileApplicationSetServiceMonitor(ctx context.Context, argocd *argoapp.ArgoCD, metricsEnabled bool, reqLogger logr.Logger) error {
	name := argocdutil.NameWithSuffix(argocd.ObjectMeta, common.ApplicationSetServiceNameSuffix)
	if metricsEnabled && argocd.Spec.ApplicationSet != nil && argocd.Spec.ApplicationSet.IsEnabled() {
		return r.createServiceMonitorIfAbsent(argocd.Namespace, argocd, name, name, reqLogger)
	}

	// deleteServiceMonitor deletes by name without checking ownership. Users may
	// already have a monitor with this name, so only delete the version we verified
	// is controlled by this ArgoCD instance.
	sm := &monitoringv1.ServiceMonitor{}
	if err := r.Client.Get(ctx, types.NamespacedName{Namespace: argocd.Namespace, Name: name}, sm); err != nil {
		return client.IgnoreNotFound(err)
	}
	if !metav1.IsControlledBy(sm, argocd) {
		return nil
	}

	reqLogger.Info("Deleting ApplicationSet ServiceMonitor", "Namespace", sm.Namespace, "Name", sm.Name)
	return client.IgnoreNotFound(r.Client.Delete(ctx, sm, client.Preconditions{UID: &sm.UID, ResourceVersion: &sm.ResourceVersion}))
}

func (r *ArgoCDMetricsReconciler) createServiceMonitorIfAbsent(namespace string, argocd *argoapp.ArgoCD, name, serviceMonitorLabel string, reqLogger logr.Logger) error {
	existingServiceMonitor := &monitoringv1.ServiceMonitor{}
	err := r.Client.Get(context.TODO(), types.NamespacedName{Name: name, Namespace: namespace}, existingServiceMonitor)
	if err == nil {
		reqLogger.Info("A ServiceMonitor instance already exists",
			"Namespace", existingServiceMonitor.Namespace, "Name", existingServiceMonitor.Name)
		return nil
	}
	if errors.IsNotFound(err) {
		serviceMonitor := newServiceMonitor(namespace, name, serviceMonitorLabel)
		reqLogger.Info("Creating a new ServiceMonitor instance",
			"Namespace", serviceMonitor.Namespace, "Name", serviceMonitor.Name)

		// Set the ArgoCD instance as the owner and controller
		if err := controllerutil.SetControllerReference(argocd, serviceMonitor, r.Scheme); err != nil {
			reqLogger.Error(err, "Error setting read role owner ref",
				"Namespace", serviceMonitor.Namespace, "Name", serviceMonitor.Name, "ArgoCD Name", argocd.Name)
			return err
		}

		err = r.Client.Create(context.TODO(), serviceMonitor)
		if err != nil {
			reqLogger.Error(err, "Error creating a new ServiceMonitor instance",
				"Namespace", serviceMonitor.Namespace, "Name", serviceMonitor.Name)
			return err
		}

		return nil
	}
	reqLogger.Error(err, "Error querying for ServiceMonitor", "Namespace", namespace, "Name", name)
	return err
}

func (r *ArgoCDMetricsReconciler) deleteServiceMonitor(name string, namespace string, reqLogger logr.Logger) error {

	err := r.Client.Delete(context.TODO(), &monitoringv1.ServiceMonitor{ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: name}})
	if err != nil {
		if !errors.IsNotFound(err) {
			reqLogger.Error(err, "Error deleting servicemonitor",
				"Namespace", namespace)
			return err
		}
	}
	return nil

}

func (r *ArgoCDMetricsReconciler) reconcileOperatorMetricsServiceMonitor(reqLogger logr.Logger) error {

	data, err := os.ReadFile(operatorPodNamespacePath)
	if err != nil {
		if os.IsNotExist(err) {
			reqLogger.Info(fmt.Sprintf("Unable to retrieve the operator's running namespace via '%s': you should only see this message when running within unit tests, otherwise it is an error.", operatorPodNamespacePath))
			return nil
		}
		reqLogger.Error(err, "Error retrieving operator's running namespace")
		return err
	}

	operatorNS := string(data)
	desiredMetricsServerName := operatorMetricsServiceName + "." + operatorNS + ".svc"

	existingServiceMonitor := &monitoringv1.ServiceMonitor{}
	err = r.Client.Get(context.TODO(), types.NamespacedName{Name: operatorMetricsMonitorName, Namespace: operatorNS}, existingServiceMonitor)

	if err != nil {
		if !errors.IsNotFound(err) {
			reqLogger.Error(err, "Error querying for ServiceMonitor", "Namespace", operatorNS, "Name", operatorMetricsMonitorName)
			return err
		}

		// no svc monitor found, nothing to do
		return nil
	}

	currentServerName := existingServiceMonitor.Spec.Endpoints[0].TLSConfig.ServerName
	if currentServerName == nil || *currentServerName != desiredMetricsServerName {
		existingServiceMonitor.Spec.Endpoints[0].TLSConfig.ServerName = &desiredMetricsServerName
		return r.Client.Update(context.TODO(), existingServiceMonitor)
	}

	return nil
}

func (r *ArgoCDMetricsReconciler) createPrometheusRulesIfAbsent(namespace string, argocd *argoapp.ArgoCD, reqLogger logr.Logger) error {
	if err := r.createPrometheusRuleIfAbsent(newPrometheusRule(namespace), argocd, reqLogger); err != nil {
		return err
	}
	return r.createPrometheusRuleIfAbsent(newSyncLoopPrometheusRule(namespace), argocd, reqLogger)
}

func (r *ArgoCDMetricsReconciler) createPrometheusRuleIfAbsent(alertRule *monitoringv1.PrometheusRule, argocd *argoapp.ArgoCD, reqLogger logr.Logger) error {
	existingAlertRule := &monitoringv1.PrometheusRule{}
	err := r.Client.Get(context.TODO(), types.NamespacedName{Name: alertRule.Name, Namespace: alertRule.Namespace}, existingAlertRule)
	if err == nil {
		reqLogger.Info("An alert rule instance already exists",
			"Namespace", existingAlertRule.Namespace, "Name", existingAlertRule.Name)
		return nil
	}
	if !errors.IsNotFound(err) {
		reqLogger.Error(err, "Error querying for existing alert rule",
			"Namespace", alertRule.Namespace, "Name", alertRule.Name)
		return err
	}

	reqLogger.Info("Creating new alert rule",
		"Namespace", alertRule.Namespace, "Name", alertRule.Name)

	if err := controllerutil.SetControllerReference(argocd, alertRule, r.Scheme); err != nil {
		reqLogger.Error(err, "Error setting alert rule owner ref",
			"Namespace", alertRule.Namespace, "Name", alertRule.Name, "ArgoCD Name", argocd.Name)
		return err
	}

	if err := r.Client.Create(context.TODO(), alertRule); err != nil {
		reqLogger.Error(err, "Error creating a new alert rule",
			"Namespace", alertRule.Namespace, "Name", alertRule.Name)
		return err
	}

	return nil
}

func (r *ArgoCDMetricsReconciler) reconcileDashboards(reqLogger logr.Logger) error {
	err := r.Client.Get(context.TODO(), types.NamespacedName{Name: dashboardNamespace}, &corev1.Namespace{})
	if err != nil {
		reqLogger.Info("Monitoring dashboards are not supported on this cluster, skipping dashboard installation",
			"Namespace", dashboardNamespace)
		return nil
	}

	entries, err := dashboards.ReadDir(dashboardFolder)
	if err != nil {
		reqLogger.Error(err, "Could not read list of embedded dashboards")
		return err
	}

	for _, entry := range entries {
		reqLogger.Info("Processing dashboard", "Namespace", dashboardNamespace, "Name", entry.Name())

		if !entry.IsDir() {
			dashboard, err := newDashboardConfigMap(entry.Name(), dashboardNamespace)
			if err != nil {
				reqLogger.Info("There was an error creating dashboard ", "Namespace", dashboardNamespace, "Name", entry.Name())
				continue
			}

			existingDashboard := &corev1.ConfigMap{}

			err = r.Client.Get(context.TODO(), types.NamespacedName{Name: dashboard.Name, Namespace: dashboardNamespace}, existingDashboard)
			if err == nil {
				reqLogger.Info("A dashboard instance already exists",
					"Namespace", existingDashboard.Namespace, "Name", existingDashboard.Name)

				// See if we need to reconcile based on dashboard data only to allow users
				// to disable dashboard via label if so desired. Note that disabling it
				// will be reset if dashboard changes in newer version of operator.
				if existingDashboard.Data[entry.Name()] != dashboard.Data[entry.Name()] {
					reqLogger.Info("Dashboard data does not match expectation, reconciling",
						"Namespace", dashboard.Namespace, "Name", dashboard.Name)
					err := r.Client.Update(context.TODO(), dashboard)
					if err != nil {
						reqLogger.Error(err, "Error updating dashboard",
							"Namespace", dashboard.Namespace, "Name", dashboard.Name)
					}
				}
				continue
			}

			if errors.IsNotFound(err) {
				reqLogger.Info("Creating new dashboard",
					"Namespace", dashboard.Namespace, "Name", dashboard.Name)
				err := r.Client.Create(context.TODO(), dashboard)
				if err != nil {
					reqLogger.Error(err, "Error creating a new dashboard",
						"Namespace", dashboard.Namespace, "Name", dashboard.Name)
				}
			}
		}
	}
	return nil
}

func newDashboardConfigMap(filename string, namespace string) (*corev1.ConfigMap, error) {

	name := strings.TrimSuffix(filename, filepath.Ext(filename))

	objectMeta := metav1.ObjectMeta{
		Name:      name,
		Namespace: namespace,
		Labels: map[string]string{
			"console.openshift.io/dashboard": "true",
		},
	}
	argocdutil.AddTrackedByOperatorLabel(&objectMeta)

	content, err := dashboards.ReadFile(dashboardFolder + "/" + filename)
	if err != nil {
		return nil, err
	}

	return &corev1.ConfigMap{
		ObjectMeta: objectMeta,
		Data: map[string]string{
			filename: string(content),
		},
	}, nil
}

func newReadRole(namespace string) *rbacv1.Role {
	objectMeta := metav1.ObjectMeta{
		Name:      fmt.Sprintf(readRoleNameFormat, namespace),
		Namespace: namespace,
	}
	rules := []rbacv1.PolicyRule{
		{
			APIGroups: []string{""},
			Resources: []string{"endpoints", "services", "pods"},
			Verbs:     []string{"get", "list", "watch"},
		},
	}
	return &rbacv1.Role{
		ObjectMeta: objectMeta,
		Rules:      rules,
	}
}

func newReadRoleBinding(namespace string) *rbacv1.RoleBinding {
	objectMeta := metav1.ObjectMeta{
		Name:      fmt.Sprintf(readRoleBindingNameFormat, namespace),
		Namespace: namespace,
	}
	roleRef := rbacv1.RoleRef{
		APIGroup: "rbac.authorization.k8s.io",
		Kind:     "Role",
		Name:     fmt.Sprintf(readRoleNameFormat, namespace),
	}
	subjects := []rbacv1.Subject{
		{
			Kind:      "ServiceAccount",
			Name:      "prometheus-k8s",
			Namespace: "openshift-monitoring",
		},
	}
	return &rbacv1.RoleBinding{
		ObjectMeta: objectMeta,
		RoleRef:    roleRef,
		Subjects:   subjects,
	}
}

func newServiceMonitor(namespace, name, matchLabel string) *monitoringv1.ServiceMonitor {
	objectMeta := metav1.ObjectMeta{
		Name:      name,
		Namespace: namespace,
		Labels: map[string]string{
			"release": "prometheus-operator",
		},
	}
	spec := monitoringv1.ServiceMonitorSpec{
		Selector: metav1.LabelSelector{
			MatchLabels: map[string]string{
				"app.kubernetes.io/name": matchLabel,
			},
		},
		Endpoints: []monitoringv1.Endpoint{
			{
				Port: "metrics",
			},
		},
	}
	return &monitoringv1.ServiceMonitor{
		ObjectMeta: objectMeta,
		Spec:       spec,
	}
}

func newPrometheusRule(namespace string) *monitoringv1.PrometheusRule {
	// The namespace used in the alert rule is not the namespace of the
	// running application, it is the namespace that the corresponding
	// ArgoCD application metadata was created in.  This is needed to
	// scope this alert rule to only fire for applications managed
	// by the ArgoCD instance installed in this namespace.
	expr := fmt.Sprintf("argocd_app_info{namespace=\"%s\",sync_status=\"OutOfSync\"} > 0", namespace)

	objectMeta := metav1.ObjectMeta{
		Name:      alertRuleName,
		Namespace: namespace,
	}
	spec := monitoringv1.PrometheusRuleSpec{
		Groups: []monitoringv1.RuleGroup{
			{
				Name: "GitOpsOperatorArgoCD",
				Rules: []monitoringv1.Rule{
					{
						Alert: "ArgoCDSyncAlert",
						Annotations: map[string]string{
							"summary":     "Argo CD application is out of sync",
							"description": "Argo CD application {{ $labels.name }} is out of sync. Check ArgoCDSyncAlert status, this alert is designed to notify that an application managed by Argo CD is out of sync.",
						},
						Expr: intstr.IntOrString{
							Type:   intstr.String,
							StrVal: expr,
						},
						For: ptr.To((monitoringv1.Duration)("5m")),
						Labels: map[string]string{
							"severity": "warning",
						},
					},
				},
			},
		},
	}
	return &monitoringv1.PrometheusRule{
		ObjectMeta: objectMeta,
		Spec:       spec,
	}
}

// newSyncLoopPrometheusRule defines alerts for sustained application sync rates.
func newSyncLoopPrometheusRule(namespace string) *monitoringv1.PrometheusRule {
	return &monitoringv1.PrometheusRule{
		ObjectMeta: metav1.ObjectMeta{
			Name:      syncLoopAlertRuleName,
			Namespace: namespace,
		},
		Spec: monitoringv1.PrometheusRuleSpec{
			Groups: []monitoringv1.RuleGroup{
				{
					Name: "GitOpsOperatorArgoCDSyncLoop",
					Rules: []monitoringv1.Rule{
						newRecordingRule("gitops:argocd_app_sync:rate10m",
							fmt.Sprintf(`sum by (name, namespace) (rate(argocd_app_sync_total{namespace="%s"}[10m]))`, namespace)),
						newRecordingRule("gitops:argocd_app_sync_failed:rate10m",
							fmt.Sprintf(`sum by (name, namespace) (rate(argocd_app_sync_total{namespace="%s",phase=~"Error|Failed"}[10m]))`, namespace)),
						newAlertRule("ArgoCDAppSyncLoop", "warning", "20m",
							fmt.Sprintf(`gitops:argocd_app_sync:rate10m{namespace="%s"} > 0.01`, namespace),
							"Argo CD application is syncing continuously",
							"Argo CD application {{ $labels.name }} in namespace {{ $labels.namespace }} has a sustained sync rate above 0.01/s (about one sync every ~100s) for 20m. This often indicates a selfHeal conflict (for example HPA fighting declared replicas). Check application sync history, diff, and conflicting controllers."),
						newAlertRule("ArgoCDAppSyncFailureLoop", "warning", "15m",
							fmt.Sprintf(`gitops:argocd_app_sync_failed:rate10m{namespace="%s"} > 0.005`, namespace),
							"Argo CD application syncs are failing repeatedly",
							"Argo CD application {{ $labels.name }} in namespace {{ $labels.namespace }} has a sustained failed sync rate above 0.005/s for 15m. Investigate the application operation status and sync errors."),
					},
				},
			},
		},
	}
}

func newRecordingRule(name, expr string) monitoringv1.Rule {
	return monitoringv1.Rule{
		Record: name,
		Expr:   intstr.FromString(expr),
	}
}

func newAlertRule(name, severity, duration, expr, summary, description string) monitoringv1.Rule {
	return monitoringv1.Rule{
		Alert: name,
		Annotations: map[string]string{
			"summary":     summary,
			"description": description,
		},
		Expr: intstr.FromString(expr),
		For:  new(monitoringv1.Duration(duration)),
		Labels: map[string]string{
			"severity": severity,
		},
	}
}
