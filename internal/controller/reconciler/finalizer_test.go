// SPDX-FileCopyrightText: 2026 The devantler-tech Authors and The Crossplane Authors
//
// SPDX-License-Identifier: Apache-2.0

package reconciler

import (
	"context"
	"testing"

	"github.com/crossplane/crossplane-runtime/v2/pkg/meta"
	"github.com/crossplane/crossplane-runtime/v2/pkg/reconciler/managed"
	xpv2 "github.com/crossplane/crossplane/apis/v2/core/v2"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/devantler-tech/provider-stalwart/apis/v1alpha1"
)

// TestFinalizerKeepsStatus adds the finalizer to a resource whose status is set
// but not stored yet, as after the first Observe of an existing resource. The
// status must survive, and storing it afterwards must not conflict.
func TestFinalizerKeepsStatus(t *testing.T) {
	ctx := context.Background()
	scheme := runtime.NewScheme()
	if err := v1alpha1.SchemeBuilder.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	cr := &v1alpha1.Setting{ObjectMeta: metav1.ObjectMeta{Namespace: "default", Name: "existing"}}
	kube := fake.NewClientBuilder().WithScheme(scheme).WithObjects(cr).WithStatusSubresource(cr).Build()
	key := client.ObjectKeyFromObject(cr)
	if err := kube.Get(ctx, key, cr); err != nil {
		t.Fatal(err)
	}

	cr.SetConditions(xpv2.Available())
	if err := newFinalizer(kube).AddFinalizer(ctx, cr); err != nil {
		t.Fatalf("AddFinalizer() error = %v", err)
	}
	if err := kube.Status().Update(ctx, cr); err != nil {
		t.Fatalf("Status().Update() error = %v", err)
	}

	got := &v1alpha1.Setting{}
	if err := kube.Get(ctx, key, got); err != nil {
		t.Fatal(err)
	}
	if !meta.FinalizerExists(got, managed.FinalizerName) {
		t.Errorf("finalizers = %v, want %s", got.GetFinalizers(), managed.FinalizerName)
	}
	if c := got.GetCondition(xpv2.TypeReady); c.Reason != xpv2.ReasonAvailable {
		t.Errorf("Ready condition = %+v, want Available", c)
	}
}
