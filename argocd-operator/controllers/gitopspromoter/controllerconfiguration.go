// Copyright 2026 ArgoCD Operator Developers
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//	http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package gitopspromoter

import (
	"context"
	"fmt"
	"reflect"
	"time"

	"sigs.k8s.io/controller-runtime/pkg/client"

	promoter "github.com/argoproj-labs/gitops-promoter/api/v1alpha1"
	"k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	argoproj "github.com/redhat-developer/gitops-operator/argocd-operator/api/v1beta1"
	"github.com/redhat-developer/gitops-operator/argocd-operator/common"
	"github.com/redhat-developer/gitops-operator/argocd-operator/controllers/argoutil"
)

// ReconcilePromoterControllerConfiguration reconciles the Promoter's ControllerConfiguration. It handles creation, updating, and deletion.
func ReconcilePromoterControllerConfiguration(client client.Client, compName string, cr *argoproj.ArgoCD) (*promoter.ControllerConfiguration, error) {
	controllerConfiguration := buildControllerConfiguration(compName, cr)

	allowed := argoutil.IsNamespaceClusterConfigNamespace(cr.Namespace)

	exists := true
	if err := argoutil.FetchObject(client, controllerConfiguration.Namespace, controllerConfiguration.Name, controllerConfiguration); err != nil {
		if !errors.IsNotFound(err) {
			return nil, fmt.Errorf("failed to get existing controller configuration %s: %v", controllerConfiguration.Name, err)
		}
		exists = false
	}

	if exists {
		if !cr.Spec.Promoter.IsEnabled() || !allowed {
			expectedLabels := buildLabelsForPromoterResources(compName, cr)
			if controllerConfiguration.Labels[common.ArgoCDKeyManagedBy] != expectedLabels[common.ArgoCDKeyManagedBy] {
				return controllerConfiguration, nil
			}
			argoutil.LogResourceDeletion(log, controllerConfiguration, "promoter controller configuration is being deleted due to being disabled")
			if err := client.Delete(context.Background(), controllerConfiguration); err != nil {
				return nil, fmt.Errorf("failed to delete controller configuration %s: %v", controllerConfiguration.Name, err)
			}
			return controllerConfiguration, nil
		}

		// Upgrade path: older ControllerConfigurations lack work-queue sections that the
		// current CRD marks required. Merge defaults for unset sections only; never overwrite
		// user-tuned values.
		if mergeMissingControllerConfigurationDefaults(&controllerConfiguration.Spec, &buildControllerConfiguration(compName, cr).Spec) {
			argoutil.LogResourceUpdate(log, controllerConfiguration, "merging missing controller configuration work-queue defaults")
			if err := client.Update(context.Background(), controllerConfiguration); err != nil {
				return nil, fmt.Errorf("failed to update controller configuration %s: %v", controllerConfiguration.Name, err)
			}
		}
		return controllerConfiguration, nil
	}

	if !cr.Spec.Promoter.IsEnabled() || !allowed {
		return controllerConfiguration, nil
	}

	argoutil.LogResourceCreation(log, controllerConfiguration)
	if err := client.Create(context.Background(), controllerConfiguration); err != nil {
		return nil, fmt.Errorf("failed to create controller configuration %s: %v", controllerConfiguration.Name, err)
	}
	return controllerConfiguration, nil
}

// buildControllerConfiguration builds the full default ControllerConfiguration
func buildControllerConfiguration(compName string, cr *argoproj.ArgoCD) *promoter.ControllerConfiguration {
	return &promoter.ControllerConfiguration{
		ObjectMeta: metav1.ObjectMeta{
			// At the current moment, the controller fetches a configuration with the hard coded name of promoter-controller-configuration
			// https://github.com/argoproj-labs/gitops-promoter/blob/1f41d319c802c593ac91247ffe30b822680cfdd5/internal/settings/manager.go#L17
			Name:      "promoter-controller-configuration",
			Namespace: cr.Namespace,
			Labels:    buildLabelsForPromoterResources(compName, cr),
		},
		Spec: promoter.ControllerConfigurationSpec{
			PromotionStrategy: promoter.PromotionStrategyConfiguration{
				WorkQueue: buildDefaultWorkQueueSettings(10),
			},
			ChangeTransferPolicyHistory: promoter.ChangeTransferPolicyHistoryConfiguration{
				WorkQueue: buildDefaultWorkQueueSettings(5),
			},
			ChangeTransferPolicy: promoter.ChangeTransferPolicyConfiguration{
				WorkQueue: buildDefaultWorkQueueSettings(10),
			},
			PullRequest: promoter.PullRequestConfiguration{
				WorkQueue: buildDefaultWorkQueueSettings(10),
				Template: promoter.PullRequestTemplate{
					Title:       "Promote {{ with .ChangeTransferPolicy.Spec.ActivePath }}`{{ . }}` {{ end }}({{ trunc 5 .ChangeTransferPolicy.Status.Proposed.Dry.Sha }}) to `{{ .ChangeTransferPolicy.Spec.ActiveBranch }}`",
					Description: "This PR is promoting {{ with .ChangeTransferPolicy.Spec.ActivePath }}`{{ . }}` on {{ end }}the environment branch `{{ .ChangeTransferPolicy.Spec.ActiveBranch }}` from dry sha {{ .ChangeTransferPolicy.Status.Active.Dry.Sha }} to {{ .ChangeTransferPolicy.Status.Proposed.Dry.Sha }}.",
				},
			},
			CommitStatus: promoter.CommitStatusConfiguration{
				WorkQueue: buildDefaultWorkQueueSettings(10),
			},
			ArgoCDCommitStatus: promoter.ArgoCDCommitStatusConfiguration{
				WorkQueue:              buildDefaultWorkQueueSettings(10),
				WatchLocalApplications: true,
			},
			TimedCommitStatus: promoter.TimedCommitStatusConfiguration{
				WorkQueue: buildDefaultWorkQueueSettings(10),
			},
			GitCommitStatus: promoter.GitCommitStatusConfiguration{
				WorkQueue: buildDefaultWorkQueueSettings(10),
			},
			WebRequestCommitStatus: promoter.WebRequestCommitStatusConfiguration{
				WorkQueue: buildDefaultWorkQueueSettings(10),
			},
			DependentsSuccessfulCommitStatus: promoter.DependentsSuccessfulCommitStatusConfiguration{
				WorkQueue: buildDefaultWorkQueueSettings(10),
			},
			ScheduledCommitStatus: promoter.ScheduledCommitStatusConfiguration{
				WorkQueue: buildDefaultWorkQueueSettings(10),
			},
			RestoreActiveCommit: promoter.RestoreActiveCommitConfiguration{
				WorkQueue: buildDefaultWorkQueueSettings(10),
			},
		},
	}
}

// buildDefaultWorkQueueSettings creates the default settings for a WorkQueue,
// matching upstream gitops-promoter config/config/controllerconfiguration.yaml.
func buildDefaultWorkQueueSettings(maxConcurrentReconciles int) promoter.WorkQueue {
	return promoter.WorkQueue{
		MaxConcurrentReconciles: maxConcurrentReconciles,
		RequeueDuration: metav1.Duration{
			Duration: 5 * time.Minute,
		},
		RateLimiter: promoter.RateLimiter{
			MaxOf: []promoter.RateLimiterTypes{
				{
					Bucket: &promoter.Bucket{
						Qps: 10, Bucket: 100,
					},
				},
				{
					FastSlow: &promoter.FastSlow{
						FastDelay: metav1.Duration{
							Duration: 1 * time.Second,
						},
						SlowDelay: metav1.Duration{
							Duration: 5 * time.Minute,
						},
						MaxFastAttempts: 3,
					},
				},
			},
		},
	}
}

// mergeMissingControllerConfigurationDefaults fills required work-queue sections that are
// unset on an existing ControllerConfiguration (typical after upgrading to a CRD that added
// new required controllers). Returns true when the object was mutated.
func mergeMissingControllerConfigurationDefaults(existing, defaults *promoter.ControllerConfigurationSpec) bool {
	changed := false

	existingValues := reflect.ValueOf(existing).Elem()
	defaultValues := reflect.ValueOf(defaults).Elem()

	for i := range existingValues.NumField() {
		existingField := existingValues.Field(i)
		defaultField := defaultValues.Field(i)
		if defaultField.Kind() != reflect.Struct {
			continue
		}

		existingWorkQueue := existingField.FieldByName("WorkQueue")
		defaultWorkQueue := defaultField.FieldByName("WorkQueue")

		if existingWorkQueue.IsValid() && isWorkQueueUnset(existingWorkQueue.Interface().(promoter.WorkQueue)) {
			// If the default workqueue for the type is field is unset then use a default workqueue with a max
			// concurrent reconcile of 10 as a default instead of just leaving it blank. This covers the case where
			// we have not set a default for that field yet.
			if isWorkQueueUnset(defaultWorkQueue.Interface().(promoter.WorkQueue)) {
				existingWorkQueue.Set(reflect.ValueOf(buildDefaultWorkQueueSettings(10)))
			} else {
				existingWorkQueue.Set(defaultWorkQueue)
			}
			changed = true
		}
	}

	return changed
}

// isWorkQueueUnset reports whether a WorkQueue is the zero value left behind when a required
// section was absent from stored JSON (or never configured).
func isWorkQueueUnset(wq promoter.WorkQueue) bool {
	return wq.MaxConcurrentReconciles == 0 &&
		wq.RequeueDuration.Duration == 0 &&
		isRateLimiterUnset(wq.RateLimiter)
}

func isRateLimiterUnset(rl promoter.RateLimiter) bool {
	return rl.FastSlow == nil &&
		rl.ExponentialFailure == nil &&
		rl.Bucket == nil &&
		len(rl.MaxOf) == 0
}

// DeleteControllerConfigurations deletes a list of ControllerConfigurations
func DeleteControllerConfigurations(c client.Client, controllerConfigList *promoter.ControllerConfigurationList) error {
	for _, config := range controllerConfigList.Items {
		argoutil.LogResourceDeletion(log, &config, "cleaning up cluster resources")
		if err := c.Delete(context.TODO(), &config); err != nil {
			return fmt.Errorf("failed to delete ControllerConfiguration %s during cleanup: %w", config.Name, err)
		}
	}
	return nil
}
