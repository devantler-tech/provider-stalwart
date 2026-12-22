// SPDX-FileCopyrightText: 2026 The devantler-tech Authors and The Crossplane Authors
//
// SPDX-License-Identifier: Apache-2.0

package setting

import (
	"context"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/crossplane/crossplane-runtime/v2/pkg/meta"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"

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
	cr.Spec.ForProvider.Match = &apiextensionsv1.JSON{Raw: []byte(match)}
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

func TestAMissingObjectIsReportedAndOnlyCreateMakesIt(t *testing.T) {
	srv, c := listeners(t)
	ctx := context.Background()
	cr := matched(`{"name": "submissions"}`, `{"useTls": true}`)
	if obs, err := ext(c).Observe(ctx, cr); err != nil || obs.ResourceExists {
		t.Fatalf("Observe = %+v, %v, want a missing object", obs, err)
	}
	if _, err := ext(c).Update(ctx, cr); err == nil || slices.Contains(srv.Calls, listenerSet) {
		t.Fatalf("Update of a missing object: error %v, calls %v, want an error and no write", err, srv.Calls)
	}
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
		"two objects match":             {`{"useTls": true}`, `{"protocol": "smtp"}`, "more than one"},
		"an empty match":                {`{}`, `{"useTls": false}`, "at least one property"},
		"a match by ID":                 {`{"id": "a"}`, `{"useTls": false}`, "without id"},
		"a value that breaks the match": {`{"name": "imaps"}`, `{"name": "other"}`, "no longer match"},
	} {
		srv, c := listeners(t)
		cr := matched(tc.match, tc.value)
		if _, err := ext(c).Observe(context.Background(), cr); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: Observe error = %v, want %q", name, err, tc.want)
		}
		if _, err := ext(c).Create(context.Background(), cr); err == nil {
			t.Errorf("%s: Create succeeded", name)
		}
		if slices.Contains(srv.Calls, listenerSet) {
			t.Errorf("%s: calls %v, want no write", name, srv.Calls)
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
