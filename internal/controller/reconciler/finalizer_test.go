// SPDX-FileCopyrightText: 2026 The devantler-tech Authors and The Crossplane Authors
//
// SPDX-License-Identifier: Apache-2.0

package reconciler

import (
	"context"
	"testing"

	"github.com/crossplane/crossplane-runtime/v2/pkg/controller"
	"github.com/crossplane/crossplane-runtime/v2/pkg/feature"
	"github.com/crossplane/crossplane-runtime/v2/pkg/logging"
	"github.com/crossplane/crossplane-runtime/v2/pkg/meta"
	"github.com/crossplane/crossplane-runtime/v2/pkg/reconciler/managed"
	xpfake "github.com/crossplane/crossplane-runtime/v2/pkg/resource/fake"
	xpv2 "github.com/crossplane/crossplane/apis/v2/core/v2"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/tools/record"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	"github.com/devantler-tech/provider-stalwart/apis/v1alpha1"
)

// manager is a fake manager that also records events.
type manager struct{ *xpfake.Manager }

func (manager) GetEventRecorderFor(string) record.EventRecorder { return record.NewFakeRecorder(10) }

// TestFirstReconcileKeepsStatus adopts an existing resource with the reconciler
// that Setup uses. The first reconcile adds the finalizer, and must also store
// the status that Observe set.
func TestFirstReconcileKeepsStatus(t *testing.T) {
	scheme := runtime.NewScheme()
	if err := v1alpha1.SchemeBuilder.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	cr := &v1alpha1.Setting{ObjectMeta: metav1.ObjectMeta{Namespace: "default", Name: "existing"}}
	// The API server sets this default. Without it the reconciler is paused.
	cr.SetManagementPolicies(xpv2.ManagementPolicies{xpv2.ManagementActionAll})
	kube := fake.NewClientBuilder().WithScheme(scheme).WithObjects(cr).WithStatusSubresource(cr).Build()
	external := managed.TypedExternalClientFns[*v1alpha1.Setting]{
		ObserveFn: func(_ context.Context, cr *v1alpha1.Setting) (managed.ExternalObservation, error) {
			cr.SetConditions(xpv2.Available())
			return managed.ExternalObservation{ResourceExists: true, ResourceUpToDate: true}, nil
		},
		DisconnectFn: func(context.Context) error { return nil },
	}
	flags := &feature.Flags{}
	flags.Enable(feature.EnableBetaManagementPolicies)
	r := newReconciler(manager{&xpfake.Manager{Client: kube, Scheme: scheme}},
		controller.Options{Logger: logging.NewNopLogger(), Features: flags},
		Kind{
			GroupKind: v1alpha1.SettingGroupKind,
			GVK:       v1alpha1.SettingGroupVersionKind,
			Options: []managed.ReconcilerOption{managed.WithTypedExternalConnector(
				managed.TypedExternalConnectorFn[*v1alpha1.Setting](func(context.Context, *v1alpha1.Setting) (managed.TypedExternalClient[*v1alpha1.Setting], error) {
					return external, nil
				}))},
		})

	key := client.ObjectKeyFromObject(cr)
	if _, err := r.Reconcile(t.Context(), reconcile.Request{NamespacedName: key}); err != nil {
		t.Fatal(err)
	}
	got := &v1alpha1.Setting{}
	if err := kube.Get(t.Context(), key, got); err != nil {
		t.Fatal(err)
	}
	if !meta.FinalizerExists(got, managed.FinalizerName) {
		t.Errorf("finalizers = %v, want %s", got.GetFinalizers(), managed.FinalizerName)
	}
	if c := got.GetCondition(xpv2.TypeSynced); c.Reason != xpv2.ReasonReconcileSuccess {
		t.Errorf("Synced condition = %+v, want ReconcileSuccess", c)
	}
	if c := got.GetCondition(xpv2.TypeReady); c.Reason != xpv2.ReasonAvailable {
		t.Errorf("Ready condition = %+v, want Available", c)
	}
}
