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
	systemType    = "SystemSettings"
	domainID      = "defaultDomainId"
	exampleDomain = `{"name": "example.com"}`
)

// domains starts a fake server with two domains and no default domain.
func domains(t *testing.T) (*stalwarttest.Server, *stalwart.Client) {
	t.Helper()
	srv, c := controllertest.Client(t)
	srv.Singletons[systemType] = map[string]any{domainID: nil, "maxConnections": float64(8)}
	srv.Keyed = map[string]map[string]map[string]any{"Domain": {
		"d1": {nameKey: "example.org", "isEnabled": true},
		"d2": {nameKey: "example.com", "isEnabled": true},
	}}
	return srv, c
}

func referring(value, match string) *v1alpha1.Setting {
	cr := setting(systemType, value, true)
	r := v1alpha1.Reference{Property: domainID, Object: "Domain"}
	if err := json.Unmarshal([]byte(match), &r.Match); err != nil {
		panic(err)
	}
	cr.Spec.ForProvider.References = []v1alpha1.Reference{r}
	return cr
}

func TestAReferenceIsComparedAndWrittenAsAnID(t *testing.T) {
	srv, c := domains(t)
	ctx := context.Background()
	cr := referring(`{"maxConnections": 8}`, exampleDomain)
	if obs, err := ext(c).Observe(ctx, cr); err != nil || obs.ResourceUpToDate || !slices.Equal(cr.Status.AtProvider.Differs, []string{domainID}) {
		t.Fatalf("Observe = %+v, %v, differs %v, want only %s", obs, err, cr.Status.AtProvider.Differs, domainID)
	}
	if _, err := ext(c).Update(ctx, cr); err != nil || srv.Singletons[systemType][domainID] != "d2" {
		t.Fatalf("Update: %v, %s = %v, want d2", err, domainID, srv.Singletons[systemType][domainID])
	}
	if obs, err := ext(c).Observe(ctx, cr); err != nil || !obs.ResourceUpToDate {
		t.Fatalf("Observe after the write = %+v, %v, want up to date", obs, err)
	}
	// A rebuilt server gives the domain another ID: the reference follows it.
	d := srv.Keyed["Domain"]
	d["d9"] = d["d2"]
	delete(d, "d2")
	if obs, err := ext(c).Observe(ctx, cr); err != nil || obs.ResourceUpToDate {
		t.Errorf("Observe after the ID changed = %+v, %v, want a difference", obs, err)
	}
	if _, err := ext(c).Update(ctx, cr); err != nil || srv.Singletons[systemType][domainID] != "d9" {
		t.Errorf("Update after the ID changed: %v, %s = %v, want d9", err, domainID, srv.Singletons[systemType][domainID])
	}
}

func TestAnUnclearReferenceWritesNothing(t *testing.T) {
	for name, tc := range map[string]struct{ value, match, want string }{
		"no such object":    {`{}`, `{"name": "example.net"}`, "no Domain"},
		"two objects":       {`{}`, `{"directory": "main"}`, "more than one"},
		"an empty match":    {`{}`, `{}`, "at least one property"},
		"also in the value": {`{"defaultDomainId": "d1"}`, exampleDomain, "references"},
	} {
		srv, c := domains(t)
		for _, d := range srv.Keyed["Domain"] {
			d["directory"] = "main"
		}
		cr := referring(tc.value, tc.match)
		if _, err := ext(c).Observe(context.Background(), cr); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: Observe error = %v, want %q", name, err, tc.want)
		}
		cr.Status.AtProvider.ReloadPending = true
		if _, err := ext(c).Update(context.Background(), cr); err == nil || slices.Contains(srv.Calls, "x:SystemSettings/set") || srv.Reloads != 0 {
			t.Errorf("%s: Update error %v, calls %v, want an error and no write or reload", name, err, srv.Calls)
		}
		if !cr.Status.AtProvider.ReloadPending {
			t.Errorf("%s: the owed reload was forgotten", name)
		}
	}
}

// TestAnEmptyListOfReferencesIsNone: it does not hold back an owed reload when
// the object cannot be read.
func TestAnEmptyListOfReferencesIsNone(t *testing.T) {
	for name, tc := range map[string]struct {
		references []v1alpha1.Reference
		want       bool
	}{
		"left out": {nil, false},
		"empty":    {[]v1alpha1.Reference{}, false},
		"one":      {[]v1alpha1.Reference{{Property: domainID}}, true},
	} {
		if got := looksUp(v1alpha1.SettingParameters{References: tc.references}); got != tc.want {
			t.Errorf("%s: looksUp = %v, want %v", name, got, tc.want)
		}
	}
}

// TestAReferenceToAFullType: the limit on creating objects of a type says
// nothing about referring to them.
func TestAReferenceToAFullType(t *testing.T) {
	srv, c := domains(t)
	for i := range maxManaged {
		srv.Keyed["Domain"][fmt.Sprintf("x%d", i)] = map[string]any{nameKey: fmt.Sprintf("extra-%d.example", i)}
	}
	if _, err := ext(c).Update(context.Background(), referring(`{}`, exampleDomain)); err != nil || srv.Singletons[systemType][domainID] != "d2" {
		t.Errorf("Update: %v, %s = %v, want d2", err, domainID, srv.Singletons[systemType][domainID])
	}
	if _, err := ext(c).Observe(context.Background(), referring(`{}`, `{"name": "example.net"}`)); err == nil || !strings.Contains(err.Error(), "no Domain has the properties of match") || strings.Contains(err.Error(), "creates no more") {
		t.Errorf("Observe error = %v, want only that the domain is missing", err)
	}
}
