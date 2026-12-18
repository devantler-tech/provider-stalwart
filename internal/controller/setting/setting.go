// SPDX-FileCopyrightText: 2026 The devantler-tech Authors and The Crossplane Authors
//
// SPDX-License-Identifier: Apache-2.0

// Package setting reconciles Setting managed resources with the singleton
// management objects of a Stalwart server.
package setting

import (
	"context"
	"encoding/json"
	"maps"
	"reflect"
	"slices"
	"strings"
	"sync"

	"github.com/crossplane/crossplane-runtime/v2/pkg/controller"
	"github.com/crossplane/crossplane-runtime/v2/pkg/errors"
	"github.com/crossplane/crossplane-runtime/v2/pkg/meta"
	"github.com/crossplane/crossplane-runtime/v2/pkg/reconciler/managed"
	xpv2 "github.com/crossplane/crossplane/apis/v2/core/v2"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	ctrl "sigs.k8s.io/controller-runtime"

	"github.com/devantler-tech/provider-stalwart/apis/v1alpha1"
	"github.com/devantler-tech/provider-stalwart/internal/clients/stalwart"
	"github.com/devantler-tech/provider-stalwart/internal/controller/reconciler"
)

const (
	errExternalName = "the crossplane.io/external-name annotation is not this Setting's spec.forProvider.object %q"
	errGet          = "cannot get the %s settings"
	errLive         = "the server sent a %s setting that is not JSON"
	errUpdate       = "cannot update the %s settings"
	errReload       = "updated the %s settings, but cannot reload the server's settings"
	errValue        = "spec.forProvider.value must be a JSON object of properties, without id"
)

// variantKey names the variant of an object value: values of different
// variants are never merged.
const variantKey = "@type"

// SetupGated adds a controller that reconciles Settings once their CRD
// exists.
func SetupGated(mgr ctrl.Manager, o controller.Options, s stalwart.Settings) error {
	return reconciler.SetupGated(mgr, o, reconciler.Kind{
		GroupKind: v1alpha1.SettingGroupKind,
		GVK:       v1alpha1.SettingGroupVersionKind,
		Object:    &v1alpha1.Setting{},
		List:      &v1alpha1.SettingList{},
		Options: []managed.ReconcilerOption{
			managed.WithTypedExternalConnector[*v1alpha1.Setting](&reconciler.Connector[*v1alpha1.Setting]{
				Kube:     mgr.GetClient(),
				Usage:    reconciler.NewUsageTracker(mgr.GetClient()),
				Settings: s,
				External: NewExternal,
			}),
		},
	})
}

// NewExternal returns the external client of Settings.
func NewExternal(c *stalwart.Client) managed.TypedExternalClient[*v1alpha1.Setting] {
	return &external{client: c}
}

// external is connected once per reconcile.
type external struct {
	client *stalwart.Client
}

// Observe reads the object and compares the properties the spec manages.
// Every server always has every singleton, so the object is reported
// missing only until Create has recorded the object type as the external
// name, and while the Setting is being deleted: Delete changes nothing on
// the server, so there is nothing to wait for.
func (e *external) Observe(ctx context.Context, cr *v1alpha1.Setting) (managed.ExternalObservation, error) {
	if meta.WasDeleted(cr) {
		return managed.ExternalObservation{}, nil
	}
	p := cr.Spec.ForProvider
	if err := reconciler.CheckExternalName(cr, p.Object, errExternalName); err != nil {
		return managed.ExternalObservation{}, err
	}
	want, live, err := e.read(ctx, cr)
	if err != nil {
		return managed.ExternalObservation{}, err
	}
	differs := differing(want, live)
	pending := cr.Status.AtProvider.ReloadPending
	cr.Status.AtProvider = v1alpha1.SettingObservation{Differs: differs, ReloadPending: pending}
	if meta.GetExternalName(cr) == "" {
		return managed.ExternalObservation{}, nil
	}
	cr.SetConditions(xpv2.Available())
	obs := managed.ExternalObservation{ResourceExists: true, ResourceUpToDate: len(differs) == 0 && !pending}
	var diff []string
	if len(differs) > 0 {
		// Property names only: their values can be private.
		diff = append(diff, "properties "+strings.Join(differs, ", "))
	}
	if pending {
		diff = append(diff, "a reload of the server's settings is pending")
	}
	obs.Diff = strings.Join(diff, "; ")
	return obs, nil
}

// read returns the desired and the live properties.
func (e *external) read(ctx context.Context, cr *v1alpha1.Setting) (want, live map[string]any, err error) {
	p := cr.Spec.ForProvider
	if want, err = desired(p.Value); err != nil {
		return nil, nil, err
	}
	raw, err := e.client.GetSingleton(ctx, p.Object)
	if err != nil {
		return nil, nil, errors.Wrapf(err, errGet, p.Object)
	}
	live = make(map[string]any, len(raw))
	for k, v := range raw {
		var x any
		if json.Unmarshal(v, &x) != nil {
			return nil, nil, errors.Errorf(errLive, p.Object)
		}
		live[k] = x
	}
	return want, live, nil
}

// Create sets the properties that differ, if any, and records the object
// type as the external name. Adopting a singleton that already has every
// value writes nothing.
func (e *external) Create(ctx context.Context, cr *v1alpha1.Setting) (managed.ExternalCreation, error) {
	cr.SetConditions(xpv2.Creating())
	if err := e.set(ctx, cr); err != nil {
		return managed.ExternalCreation{}, err
	}
	meta.SetExternalName(cr, cr.Spec.ForProvider.Object)
	return managed.ExternalCreation{}, nil
}

// Update sets the properties that differ.
func (e *external) Update(ctx context.Context, cr *v1alpha1.Setting) (managed.ExternalUpdate, error) {
	return managed.ExternalUpdate{}, e.set(ctx, cr)
}

// Delete changes nothing: a singleton cannot be deleted, so it keeps the
// values it has.
func (e *external) Delete(context.Context, *v1alpha1.Setting) (managed.ExternalDelete, error) {
	return managed.ExternalDelete{}, nil
}

func (e *external) Disconnect(context.Context) error { return nil }

// locks holds one mutex per object type. set holds its object's from the
// read to the reload, so that two Settings that manage different keys of one
// property cannot write back a value the other has just changed.
var locks sync.Map

func lock(object string) func() {
	m, _ := locks.LoadOrStore(object, &sync.Mutex{})
	mu, _ := m.(*sync.Mutex)
	mu.Lock()
	return mu.Unlock
}

// set sends the properties that differ, then reloads the server's settings,
// which the server needs before it serves them. It reads the object again
// first, so that the write keeps what changed on the server since Observe.
// A write marks a reload pending before it is sent, and only a successful
// reload clears the mark, which the status keeps across reconciles and
// restarts: a write the server stored but never reloaded is reloaded later.
func (e *external) set(ctx context.Context, cr *v1alpha1.Setting) error {
	p := cr.Spec.ForProvider
	defer lock(p.Object)()
	want, live, err := e.read(ctx, cr)
	if err != nil {
		return err
	}
	if differs := differing(want, live); len(differs) > 0 {
		update := make(map[string]any, len(differs))
		for _, k := range differs {
			update[k] = merge(want[k], live[k])
		}
		cr.Status.AtProvider.ReloadPending = true
		if err := e.client.UpdateSingleton(ctx, p.Object, update); err != nil {
			return errors.Wrapf(err, errUpdate, p.Object)
		}
	}
	if cr.Status.AtProvider.ReloadPending {
		if err := e.client.ReloadSettings(ctx); err != nil {
			return errors.Wrapf(err, errReload, p.Object)
		}
	}
	cr.Status.AtProvider = v1alpha1.SettingObservation{}
	return nil
}

// desired decodes the spec's value, which must be an object of properties.
// The id is the object's, never a property to set.
func desired(v apiextensionsv1.JSON) (map[string]any, error) {
	var want map[string]any
	if json.Unmarshal(v.Raw, &want) != nil || want == nil {
		return nil, errors.New(errValue)
	}
	if _, ok := want["id"]; ok {
		return nil, errors.New(errValue)
	}
	return want, nil
}

// differing returns, sorted, the properties of want whose live value does
// not match. A property the server does not report counts as null.
func differing(want, live map[string]any) []string {
	var out []string
	for k, w := range want {
		if !subset(w, live[k]) {
			out = append(out, k)
		}
	}
	slices.Sort(out)
	return out
}

// subset reports whether live matches want. Strings, booleans, numbers,
// nulls and arrays must be equal. An object matches when every key it sets
// matches the live object's: keys it leaves out are not managed. A key the
// live object lacks counts as null.
func subset(want, live any) bool {
	wm, ok := want.(map[string]any)
	if !ok {
		return reflect.DeepEqual(want, live)
	}
	lm, ok := live.(map[string]any)
	if !ok {
		return false
	}
	for k, wv := range wm {
		if !subset(wv, lm[k]) {
			return false
		}
	}
	return true
}

// merge returns the value to send for one property: the desired value, or
// for an object the live object with the desired keys merged onto it, so
// that keys the spec leaves out keep their values. An object whose @type
// differs from the live one's is another variant and replaces it whole.
func merge(want, live any) any {
	wm, ok := want.(map[string]any)
	lm, isMap := live.(map[string]any)
	if !ok || !isMap {
		return want
	}
	if t, ok := wm[variantKey]; ok && !reflect.DeepEqual(t, lm[variantKey]) {
		return want
	}
	out := maps.Clone(lm)
	for k, wv := range wm {
		out[k] = merge(wv, lm[k])
	}
	return out
}
