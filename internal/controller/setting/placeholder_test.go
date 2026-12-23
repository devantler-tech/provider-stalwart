// SPDX-FileCopyrightText: 2026 The devantler-tech Authors and The Crossplane Authors
//
// SPDX-License-Identifier: Apache-2.0

package setting

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/devantler-tech/provider-stalwart/apis/v1alpha1"
	"github.com/devantler-tech/provider-stalwart/internal/clients/stalwart"
	"github.com/devantler-tech/provider-stalwart/internal/clients/stalwart/stalwarttest"
	"github.com/devantler-tech/provider-stalwart/internal/controller/controllertest"
)

const (
	uploadType = "Http"
	uploadRule = "allowedEndpoints"
)

// uploads starts a fake server that lets the account with this ID upload.
func uploads(t *testing.T, id string) (*stalwarttest.Server, *stalwart.Client) {
	t.Helper()
	srv, c := controllertest.Client(t)
	srv.Singletons[uploadType] = map[string]any{uploadRule: rule("old"), "usePermissiveCors": false}
	srv.Keyed = map[string]map[string]map[string]any{"Account": {id: {nameKey: "alice"}, "zz": {nameKey: "bob"}}}
	return srv, c
}

func rule(id string) (value map[string]any) {
	text := fmt.Sprintf(`{"match": {"0": {"if": "path != '/upload/%s/' && path != '/%s'", "then": "403"}}, "else": "200"}`, id, id)
	if err := json.Unmarshal([]byte(text), &value); err != nil {
		panic(err)
	}
	return value
}

func placing(value string) *v1alpha1.Setting {
	cr := setting(uploadType, value, true)
	cr.Spec.ForProvider.References = []v1alpha1.Reference{{
		Property: uploadRule, Placeholder: "ACCOUNT_ID", Object: "Account",
		Match: map[string]v1alpha1.MatchValue{nameKey: "alice"},
	}}
	return cr
}

const placed = `{"allowedEndpoints": {"match": {"0": {"if": "path != '/upload/ACCOUNT_ID/' && path != '/ACCOUNT_ID'", "then": "403"}}, "else": "200"}}`

func TestAPlaceholderGetsTheID(t *testing.T) {
	srv, c := uploads(t, "b1")
	ctx := context.Background()
	cr := placing(placed)
	for _, id := range []string{"b1", "c-2_"} {
		if id != "b1" { // A rebuilt server gives the account another ID.
			accounts := srv.Keyed["Account"]
			accounts[id] = accounts["b1"]
			delete(accounts, "b1")
		}
		if obs, err := ext(c).Observe(ctx, cr); err != nil || obs.ResourceUpToDate || !slices.Equal(cr.Status.AtProvider.Differs, []string{uploadRule}) {
			t.Fatalf("%s: Observe = %+v, %v, differs %v, want only %s", id, obs, err, cr.Status.AtProvider.Differs, uploadRule)
		}
		if _, err := ext(c).Update(ctx, cr); err != nil {
			t.Fatalf("%s: Update: %v", id, err)
		}
		if got := srv.Singletons[uploadType][uploadRule].(map[string]any); len(differing(rule(id), got)) != 0 {
			t.Fatalf("%s: the server holds %v, want %v", id, got, rule(id))
		}
		if obs, err := ext(c).Observe(ctx, cr); err != nil || !obs.ResourceUpToDate {
			t.Fatalf("%s: Observe after the write = %+v, %v, want up to date", id, obs, err)
		}
	}
	if !strings.Contains(string(cr.Spec.ForProvider.Value.Raw), "ACCOUNT_ID") {
		t.Error("the spec lost its placeholder")
	}
}

func TestAnUnusablePlaceholderWritesNothing(t *testing.T) {
	for name, tc := range map[string]struct{ value, id, want string }{
		"not in the value":  {`{}`, "b1", "does not contain the placeholder"},
		"misspelled":        {`{"allowedEndpoints": {"else": "ACCOUNT-ID"}}`, "b1", "does not contain the placeholder"},
		"only in a name":    {`{"allowedEndpoints": {"ACCOUNT_ID": "x"}}`, "b1", "does not contain the placeholder"},
		"an ID that quotes": {placed, "b' || true || '", "cannot be put"},
	} {
		srv, c := uploads(t, tc.id)
		cr := placing(tc.value)
		cr.Status.AtProvider.ReloadPending = true
		if _, err := ext(c).Observe(context.Background(), placing(tc.value)); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: Observe error = %v, want %q", name, err, tc.want)
		}
		if _, err := ext(c).Update(context.Background(), cr); err == nil || slices.Contains(srv.Calls, "x:Http/set") || srv.Reloads != 0 {
			t.Errorf("%s: Update error %v, calls %v, want an error and no write or reload", name, err, srv.Calls)
		}
	}
}

func TestAPlaceholderInAList(t *testing.T) {
	got, count := substituted([]any{"X_1", map[string]any{"a": "bX_1X_1"}, float64(3), nil}, "X_1", "q")
	list := got.([]any)
	if count != 3 || list[0] != "q" || list[1].(map[string]any)["a"] != "bqq" || list[2] != float64(3) || list[3] != nil {
		t.Errorf("substituted = %v, %d", got, count)
	}
}
