// SPDX-FileCopyrightText: 2026 The devantler-tech Authors and The Crossplane Authors
//
// SPDX-License-Identifier: Apache-2.0

package setting

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/crossplane/crossplane-runtime/v2/pkg/meta"
	xpv2 "github.com/crossplane/crossplane/apis/v2/core/v2"

	"github.com/devantler-tech/provider-stalwart/apis/v1alpha1"
	"github.com/devantler-tech/provider-stalwart/internal/clients/stalwart"
	"github.com/devantler-tech/provider-stalwart/internal/clients/stalwart/stalwarttest"
	"github.com/devantler-tech/provider-stalwart/internal/controller/controllertest"
)

const (
	listenerType = "NetworkListener"
	listenerSet  = "x:NetworkListener/set"
	nameKey      = "name"
)

// listeners starts a fake server with two listeners.
func listeners(t *testing.T) (*stalwarttest.Server, *stalwart.Client) {
	t.Helper()
	srv, c := controllertest.Client(t)
	srv.Keyed = map[string]map[string]map[string]any{listenerType: {
		"a": {nameKey: "smtp", "useTls": true, "bind": map[string]any{"0.0.0.0:25": true}},
		"b": {nameKey: "imaps", "useTls": true, "bind": map[string]any{"0.0.0.0:993": true}, "protocol": "imap"},
	}}
	return srv, c
}

func matched(match, value string) *v1alpha1.Setting {
	cr := setting(listenerType, value, true)
	if err := json.Unmarshal([]byte(match), &cr.Spec.ForProvider.Match); err != nil {
		panic(err)
	}
	return cr
}

func TestAMatchPicksOneObject(t *testing.T) {
	_, c := listeners(t)
	cr := matched(`{"name": "imaps"}`, `{"useTls": false, "bind": {"0.0.0.0:993": true}}`)
	obs, err := ext(c).Observe(context.Background(), cr)
	if err != nil || !obs.ResourceExists || obs.ResourceUpToDate {
		t.Fatalf("Observe = %+v, %v, want an object that differs", obs, err)
	}
	if d := cr.Status.AtProvider.Differs; !slices.Equal(d, []string{"useTls"}) {
		t.Errorf("differs = %v, want only useTls", d)
	}
}

func TestObserveOnlyTracksReadinessWhenAMatchedListenerDisappears(t *testing.T) {
	srv, c := listeners(t)
	cr := matched(`{"name": "imaps"}`, `{}`)
	cr.SetManagementPolicies(xpv2.ManagementPolicies{xpv2.ManagementActionObserve})
	check := func(exists bool, want xpv2.Condition) {
		t.Helper()
		obs, err := ext(c).Observe(t.Context(), cr)
		if err != nil || obs.ResourceExists != exists {
			t.Fatalf("Observe = %+v, %v, want exists %t", obs, err, exists)
		}
		if got := cr.GetCondition(xpv2.TypeReady); !got.Equal(want) {
			t.Errorf("Ready = %+v, want %+v", got, want)
		}
	}
	check(true, xpv2.Available())
	srv.Lock()
	srv.HideTotal = true
	srv.Unlock()
	if _, err := ext(c).Observe(t.Context(), cr); err == nil || !cr.GetCondition(xpv2.TypeReady).Equal(xpv2.Available()) {
		t.Error("an incomplete list should fail observation and keep the last known availability")
	}
	srv.Lock()
	srv.HideTotal = false
	listener := srv.Keyed[listenerType]["b"]
	delete(srv.Keyed[listenerType], "b")
	srv.Unlock()
	check(false, xpv2.Unavailable().WithMessage("No object matches spec.forProvider.match."))
	srv.Lock()
	srv.Keyed[listenerType]["c"] = listener
	srv.Unlock()
	check(true, xpv2.Available())
	if sets(srv.Calls) != 0 {
		t.Errorf("Observe wrote or reloaded: %v", srv.Calls)
	}
}

func TestAnUpdateReachesOnlyTheMatchedObject(t *testing.T) {
	srv, c := listeners(t)
	if _, err := ext(c).Update(context.Background(), matched(`{"name": "imaps"}`, `{"useTls": false}`)); err != nil {
		t.Fatalf("Update: %v", err)
	}
	l := srv.Keyed[listenerType]
	if l["b"]["useTls"] != false || l["b"]["protocol"] != "imap" || l["a"]["useTls"] != true || len(l) != 2 || srv.Reloads != 1 {
		t.Errorf("listeners = %v after %d reloads, want only imaps changed and one reload", l, srv.Reloads)
	}
}

// TestAnObjectThatGoesWhileAReloadIsOwedIsMadeAgain: Observe reports a Setting
// that owes a reload without reading, so the reconciler calls Update.
func TestAnObjectThatGoesWhileAReloadIsOwedIsMadeAgain(t *testing.T) {
	srv, c := listeners(t)
	ctx := context.Background()
	cr := matched(`{"name": "submissions"}`, `{"useTls": true}`)
	cr.Status.AtProvider.ReloadPending = true
	if obs, err := ext(c).Observe(ctx, cr); err != nil || !obs.ResourceExists || obs.ResourceUpToDate {
		t.Fatalf("Observe = %+v, %v, want Update to be called", obs, err)
	}
	if _, err := ext(c).Update(ctx, cr); err != nil || len(srv.Keyed[listenerType]) != 3 || srv.Reloads != 1 || cr.Status.AtProvider.ReloadPending {
		t.Errorf("Update = %v, listeners %v, %d reloads, want the object made and one reload", err, srv.Keyed[listenerType], srv.Reloads)
	}
}

func TestAMissingObjectIsReportedAndOnlyCreateMakesIt(t *testing.T) {
	srv, c := listeners(t)
	ctx := context.Background()
	cr := matched(`{"name": "submissions"}`, `{"useTls": true}`)
	if obs, err := ext(c).Observe(ctx, cr); err != nil || obs.ResourceExists {
		t.Fatalf("Observe = %+v, %v, want a missing object", obs, err)
	}
	cr.SetManagementPolicies(xpv2.ManagementPolicies{xpv2.ManagementActionObserve, xpv2.ManagementActionUpdate})
	// The reconciler does not call Update for a missing object, so Observe reports it.
	if _, err := ext(c).Observe(ctx, cr); err == nil {
		t.Fatal("Observe of a missing object that may not be made: want an error")
	}
	if _, err := ext(c).Update(ctx, cr); err == nil || slices.Contains(srv.Calls, listenerSet) {
		t.Fatalf("Update alone of a missing object: error %v, calls %v, want an error and no write", err, srv.Calls)
	}
	cr.SetManagementPolicies(nil)
	if _, err := ext(c).Create(ctx, cr); err != nil {
		t.Fatalf("Create: %v", err)
	}
	if got, want := srv.Keyed[listenerType]["n2"], map[string]any{nameKey: "submissions", "useTls": true}; !reflect.DeepEqual(got, want) {
		t.Errorf("created %v, want match and value together %v", got, want)
	}
	if srv.Reloads != 1 || cr.Status.AtProvider.ReloadPending || meta.GetExternalName(cr) != listenerType {
		t.Errorf("reloads %d, pending %v, external name %q", srv.Reloads, cr.Status.AtProvider.ReloadPending, meta.GetExternalName(cr))
	}
	// A second Create, as after a lost answer, adopts the object.
	if _, err := ext(c).Create(ctx, cr); err != nil || len(srv.Keyed[listenerType]) != 3 {
		t.Errorf("second Create: %v, listeners %v, want the same object adopted", err, srv.Keyed[listenerType])
	}
}

func TestACreateWithALostAnswerStillOwesItsReload(t *testing.T) {
	srv, c := listeners(t)
	srv.FailAfterSet, srv.FailReload = "serverFail", true
	cr := matched(`{"name": "submissions"}`, `{"useTls": true}`)
	if _, err := ext(c).Create(context.Background(), cr); err == nil || !cr.Status.AtProvider.ReloadPending {
		t.Fatalf("Create = %v, pending %v, want an error and a reload still owed", err, cr.Status.AtProvider.ReloadPending)
	}
	srv.FailAfterSet, srv.FailReload = "", false
	if _, err := ext(c).Update(context.Background(), cr); err != nil || srv.Reloads != 1 || len(srv.Keyed[listenerType]) != 3 {
		t.Errorf("next reconcile: %v, %d reloads, listeners %v", err, srv.Reloads, srv.Keyed[listenerType])
	}
}

func TestAnUnclearMatchWritesNothing(t *testing.T) {
	for name, tc := range map[string]struct{ match, value, want string }{
		"two objects match":             {`{"protocol": "imap"}`, `{"useTls": false}`, "more than one"},
		"an empty match":                {`{}`, `{"useTls": false}`, "at least one property"},
		"a match by ID":                 {`{"id": "a"}`, `{"useTls": false}`, "without id"},
		"a value that breaks the match": {`{"name": "imaps"}`, `{"name": "other"}`, "no longer match"},
	} {
		srv, c := listeners(t)
		srv.Keyed[listenerType]["a"]["protocol"] = "imap"
		cr := matched(tc.match, tc.value)
		if _, err := ext(c).Observe(context.Background(), cr); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: Observe error = %v, want %q", name, err, tc.want)
		}
		if _, err := ext(c).Create(context.Background(), cr); err == nil {
			t.Errorf("%s: Create succeeded", name)
		}
		// A reload an earlier write owes waits as well.
		cr.Status.AtProvider.ReloadPending = true
		if _, err := ext(c).Update(context.Background(), cr); err == nil || !cr.Status.AtProvider.ReloadPending {
			t.Errorf("%s: Update = %v, pending %t, want an error and the reload still owed", name, err, cr.Status.AtProvider.ReloadPending)
		}
		if slices.Contains(srv.Calls, listenerSet) || srv.Reloads != 0 {
			t.Errorf("%s: calls %v, want no write or reload", name, srv.Calls)
		}
	}
}

func TestAnIncompleteListIsNotAMissingObject(t *testing.T) {
	srv, c := listeners(t)
	srv.HideTotal = true
	if _, err := ext(c).Observe(context.Background(), matched(`{"name": "submissions"}`, `{}`)); err == nil {
		t.Error("Observe reported a missing object from a list that may be incomplete")
	}
}

// onlyCreate lets the Setting observe and create, but not update.
func onlyCreate(cr *v1alpha1.Setting) *v1alpha1.Setting {
	cr.SetManagementPolicies(xpv2.ManagementPolicies{xpv2.ManagementActionObserve, xpv2.ManagementActionCreate})
	return cr
}

// TestCreateAloneNeverChangesAnExistingObject: changing an object takes
// Update, whether the Setting is new or already has its external name. An
// owed reload waits too: it would activate values the spec has withdrawn.
func TestCreateAloneNeverChangesAnExistingObject(t *testing.T) {
	for _, named := range []bool{false, true} {
		for _, pending := range []bool{false, true} {
			srv, c := listeners(t)
			cr := onlyCreate(matched(`{"name": "imaps"}`, `{"useTls": false}`))
			if !named {
				meta.SetExternalName(cr, "")
			}
			cr.Status.AtProvider.ReloadPending = pending
			// Create is called for a missing resource only, so Observe itself
			// reports a named object that differs.
			if _, err := ext(c).Observe(context.Background(), cr); errors.Is(err, errNoUpdate) != (named && !pending) {
				t.Errorf("named %t, pending %t: Observe = %v", named, pending, err)
			}
			if _, err := ext(c).Create(context.Background(), cr); !errors.Is(err, errNoUpdate) {
				t.Errorf("named %t, pending %t: Create = %v, want errNoUpdate", named, pending, err)
			}
			if slices.Contains(srv.Calls, listenerSet) || srv.Reloads != 0 || cr.Status.AtProvider.ReloadPending != pending {
				t.Errorf("named %t, pending %t: calls %v, want no write or reload", named, pending, srv.Calls)
			}
		}
	}
}

// TestCreateAdoptsAnExistingObject: with Update allowed, a new Setting takes
// over the object, and without it one that already matches.
func TestCreateAdoptsAnExistingObject(t *testing.T) {
	srv, c := listeners(t)
	cr := matched(`{"name": "imaps"}`, `{"useTls": false}`)
	meta.SetExternalName(cr, "")
	if _, err := ext(c).Create(context.Background(), cr); err != nil || srv.Keyed[listenerType]["b"]["useTls"] != false {
		t.Errorf("Create = %v, listener %v, want it changed", err, srv.Keyed[listenerType]["b"])
	}
	cr = onlyCreate(matched(`{"name": "smtp"}`, `{"useTls": true}`))
	meta.SetExternalName(cr, "")
	if _, err := ext(c).Create(context.Background(), cr); err != nil || meta.GetExternalName(cr) != listenerType {
		t.Errorf("Create = %v, external name %q, want the matching object adopted", err, meta.GetExternalName(cr))
	}
}

// TestCreateAloneFinishesItsReload: a Setting that may create but not update
// still sends the reload a create owes, and changes nothing else.
func TestCreateAloneFinishesItsReload(t *testing.T) {
	srv, c := listeners(t)
	srv.FailReload = true
	ctx := context.Background()
	cr := onlyCreate(matched(`{"name": "submissions"}`, `{"useTls": true}`))
	if _, err := ext(c).Create(ctx, cr); err == nil || !cr.Status.AtProvider.ReloadPending {
		t.Fatalf("Create = %v, want a failed reload that stays owed", err)
	}
	srv.FailReload = false
	if obs, err := ext(c).Observe(ctx, cr); err != nil || obs.ResourceExists {
		t.Fatalf("Observe = %+v, %v, want missing, so that Create is called", obs, err)
	}
	if _, err := ext(c).Create(ctx, cr); err != nil || srv.Reloads != 1 || cr.Status.AtProvider.ReloadPending {
		t.Fatalf("second Create: %v, %d reloads, pending %t", err, srv.Reloads, cr.Status.AtProvider.ReloadPending)
	}
	if n := len(srv.Keyed[listenerType]); n != 3 {
		t.Errorf("%d listeners, want 3", n)
	}
	if obs, err := ext(c).Observe(ctx, cr); err != nil || !obs.ResourceExists || !obs.ResourceUpToDate {
		t.Errorf("Observe = %+v, %v, want it up to date", obs, err)
	}
}

// TestAFullTypeGetsNoMoreObjects: the provider stops creating well before a
// type has more objects than the client lists.
func TestAFullTypeGetsNoMoreObjects(t *testing.T) {
	srv, c := listeners(t)
	l := srv.Keyed[listenerType]
	fill := func(n int) {
		for i := len(l); i < n; i++ {
			l[fmt.Sprintf("x%d", i)] = map[string]any{nameKey: fmt.Sprintf("extra-%d", i)}
		}
	}
	fill(maxManaged)
	ctx := context.Background()
	if obs, err := ext(c).Observe(ctx, matched(`{"name": "imaps"}`, `{"useTls": true}`)); err != nil || !obs.ResourceUpToDate {
		t.Errorf("Observe of an object in a full type = %+v, %v", obs, err)
	}
	if _, err := ext(c).Create(ctx, matched(`{"name": "submissions"}`, `{}`)); err == nil || slices.Contains(srv.Calls, listenerSet) {
		t.Errorf("Create in a full type: error %v, want an error and no write", err)
	}
	missing := matched(`{"name": "submissions"}`, `{}`)
	missing.SetManagementPolicies(xpv2.ManagementPolicies{xpv2.ManagementActionObserve})
	for _, n := range []int{maxManaged, stalwart.MaxObjects} {
		fill(n)
		if obs, err := ext(c).Observe(ctx, missing); err != nil || obs.ResourceExists || sets(srv.Calls) != 0 {
			t.Errorf("Observe-only with %d objects = %+v, %v, want missing and no writes", n, obs, err)
		}
	}
	fill(stalwart.MaxObjects + 1)
	if _, err := ext(c).Observe(ctx, matched(`{"name": "imaps"}`, `{}`)); err == nil {
		t.Error("Observe read a type with more objects than the client lists")
	}
}
