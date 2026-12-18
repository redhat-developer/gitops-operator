/*
Copyright 2026.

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

package argocd

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	testclient "k8s.io/client-go/kubernetes/fake"
	"sigs.k8s.io/controller-runtime/pkg/client"

	argoproj "github.com/redhat-developer/gitops-operator/argocd-operator/api/v1beta1"
	"github.com/redhat-developer/gitops-operator/argocd-operator/common"
)

// argoCDInstance builds an ArgoCD CR with the given name, namespace and creation time for the
// single-instance ownership tests.
func argoCDInstance(name, namespace string, created time.Time) *argoproj.ArgoCD {
	return &argoproj.ArgoCD{
		ObjectMeta: metav1.ObjectMeta{
			Name:              name,
			Namespace:         namespace,
			CreationTimestamp: metav1.NewTime(created),
		},
	}
}

func newSingleInstanceReconciler(t *testing.T, objs ...client.Object) *ReconcileArgoCD {
	t.Helper()
	sch := makeTestReconcilerScheme(argoproj.AddToScheme)
	cl := makeTestReconcilerClient(sch, objs, nil, []runtime.Object{})
	return makeTestReconciler(cl, sch, testclient.NewSimpleClientset())
}

func TestNamespaceArgoCDOwner_OldestWins(t *testing.T) {
	base := time.Now()
	older := argoCDInstance("first", "tenant", base)
	newer := argoCDInstance("second", "tenant", base.Add(time.Hour))

	r := newSingleInstanceReconciler(t, older, newer)

	owner, err := r.namespaceArgoCDOwner(context.TODO(), "tenant")
	assert.NoError(t, err)
	assert.Equal(t, "first", owner)
}

func TestNamespaceArgoCDOwner_TieBreakByName(t *testing.T) {
	ts := time.Now()
	b := argoCDInstance("bravo", "tenant", ts)
	a := argoCDInstance("alpha", "tenant", ts)

	r := newSingleInstanceReconciler(t, b, a)

	owner, err := r.namespaceArgoCDOwner(context.TODO(), "tenant")
	assert.NoError(t, err)
	assert.Equal(t, "alpha", owner)
}

func TestNamespaceArgoCDOwner_IgnoresDeletingInstances(t *testing.T) {
	base := time.Now()
	deleting := argoCDInstance("first", "tenant", base)
	deletedTime := metav1.NewTime(base.Add(time.Minute))
	deleting.DeletionTimestamp = &deletedTime
	deleting.Finalizers = []string{"test.finalizer"} // required for a non-nil DeletionTimestamp
	survivor := argoCDInstance("second", "tenant", base.Add(time.Hour))

	r := newSingleInstanceReconciler(t, deleting, survivor)

	owner, err := r.namespaceArgoCDOwner(context.TODO(), "tenant")
	assert.NoError(t, err)
	assert.Equal(t, "second", owner)
}

func TestNamespaceArgoCDOwner_NoLiveInstance(t *testing.T) {
	r := newSingleInstanceReconciler(t)

	owner, err := r.namespaceArgoCDOwner(context.TODO(), "tenant")
	assert.NoError(t, err)
	assert.Equal(t, "", owner)
}

func TestIsOlderInstance(t *testing.T) {
	base := time.Now()
	older := argoCDInstance("z", "tenant", base)
	newer := argoCDInstance("a", "tenant", base.Add(time.Hour))

	assert.True(t, isOlderInstance(older, newer))
	assert.False(t, isOlderInstance(newer, older))

	// Equal creation time falls back to the lexicographically smaller name.
	alpha := argoCDInstance("alpha", "tenant", base)
	bravo := argoCDInstance("bravo", "tenant", base)
	assert.True(t, isOlderInstance(alpha, bravo))
	assert.False(t, isOlderInstance(bravo, alpha))
}

func TestSetNamespaceArgoCDOwnerLabel(t *testing.T) {
	ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "tenant"}}
	r := newSingleInstanceReconciler(t, ns)

	assert.NoError(t, r.setNamespaceArgoCDOwnerLabel(context.TODO(), "tenant", "first"))

	got := &corev1.Namespace{}
	assert.NoError(t, r.Get(context.TODO(), types.NamespacedName{Name: "tenant"}, got))
	assert.Equal(t, "first", got.Labels[common.ArgoCDInstanceNamespaceLabel])

	// Setting the same value again is a no-op and must not error.
	assert.NoError(t, r.setNamespaceArgoCDOwnerLabel(context.TODO(), "tenant", "first"))
}

func TestClearNamespaceArgoCDOwnerLabel(t *testing.T) {
	ns := &corev1.Namespace{
		ObjectMeta: metav1.ObjectMeta{
			Name:   "tenant",
			Labels: map[string]string{common.ArgoCDInstanceNamespaceLabel: "first"},
		},
	}
	r := newSingleInstanceReconciler(t, ns)

	// A different instance must not clear another instance's label.
	assert.NoError(t, r.clearNamespaceArgoCDOwnerLabel(context.TODO(), "tenant", "second"))
	got := &corev1.Namespace{}
	assert.NoError(t, r.Get(context.TODO(), types.NamespacedName{Name: "tenant"}, got))
	assert.Equal(t, "first", got.Labels[common.ArgoCDInstanceNamespaceLabel])

	// The owning instance clears its own label.
	assert.NoError(t, r.clearNamespaceArgoCDOwnerLabel(context.TODO(), "tenant", "first"))
	assert.NoError(t, r.Get(context.TODO(), types.NamespacedName{Name: "tenant"}, got))
	_, present := got.Labels[common.ArgoCDInstanceNamespaceLabel]
	assert.False(t, present)

	// Clearing when the namespace is already gone is a no-op.
	assert.NoError(t, r.clearNamespaceArgoCDOwnerLabel(context.TODO(), "missing", "first"))
}
