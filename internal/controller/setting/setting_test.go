// SPDX-FileCopyrightText: 2026 The devantler-tech Authors and The Crossplane Authors
//
// SPDX-License-Identifier: Apache-2.0

package setting

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/crossplane/crossplane-runtime/v2/pkg/meta"
	"github.com/crossplane/crossplane-runtime/v2/pkg/reconciler/managed"
	xpv2 "github.com/crossplane/crossplane/apis/v2/core/v2"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"

	"github.com/devantler-tech/provider-stalwart/apis/v1alpha1"
	"github.com/devantler-tech/provider-stalwart/internal/clients/stalwart"
	"github.com/devantler-tech/provider-stalwart/internal/clients/stalwart/stalwarttest"
	"github.com/devantler-tech/provider-stalwart/internal/controller/controllertest"
)

func setting(object, value string, externalName bool) *v1alpha1.Setting {
	cr := &v1alpha1.Setting{}
	cr.SetName("http")
	cr.SetNamespace("mail")
	cr.Spec.ForProvider = v1alpha1.SettingParameters{Object: object, Value: apiextensionsv1.JSON{Raw: []byte(value)}}
	if externalName {
		meta.SetExternalName(cr, object)
	}
	return cr
}

func sets(calls []string) int {
	n := 0
	for _, c := range calls {
		if strings.HasSuffix(c, "/set") {
			n++
		}
	}
	return n
}

func TestObserveBeforeCreateReportsTheObjectMissing(t *testing.T) {
	_, c := controllertest.Client(t)
	cr := setting("Http", `{"usePermissiveCors": true}`, false)
	obs, err := ext(c).Observe(context.Background(), cr)
	if err != nil || obs.ResourceExists {
		t.Fatalf("Observe = %+v, %v; want missing", obs, err)
	}
	if !reflect.DeepEqual(cr.Status.AtProvider.Differs, []string{cors}) {
		t.Errorf("differs = %v", cr.Status.AtProvider.Differs)
	}
}

// TestObserveRefusesWhatNothingWouldEnforce: the managed reconciler never calls
// Update for a missing object and marks it Synced, so without an external name
// and Create the spec would silently not be applied.
func TestObserveRefusesWhatNothingWouldEnforce(t *testing.T) {
	o, cr8, up := xpv2.ManagementActionObserve, xpv2.ManagementActionCreate, xpv2.ManagementActionUpdate
	for name, tc := range map[string]struct {
		named    bool
		policies xpv2.ManagementPolicies
		refused  bool
	}{
		"the default":               {},
		"observe only":              {policies: xpv2.ManagementPolicies{o}},
		"create":                    {policies: xpv2.ManagementPolicies{o, cr8}},
		"create and update":         {policies: xpv2.ManagementPolicies{o, cr8, up}},
		"update":                    {policies: xpv2.ManagementPolicies{o, up}, refused: true},
		"update, and an annotation": {named: true, policies: xpv2.ManagementPolicies{o, up}},
	} {
		t.Run(name, func(t *testing.T) {
			_, c := controllertest.Client(t)
			cr := setting("Http", `{"usePermissiveCors": true}`, tc.named)
			cr.SetManagementPolicies(tc.policies)
			_, err := ext(c).Observe(context.Background(), cr)
			if want := fmt.Sprintf(errUnnamed, "Http"); (err != nil) != tc.refused || (err != nil && err.Error() != want) {
				t.Errorf("Observe error = %v, want one: %t", err, tc.refused)
			}
			if !reflect.DeepEqual(cr.Status.AtProvider.Differs, []string{cors}) {
				t.Errorf("differs = %v, want the live difference shown", cr.Status.AtProvider.Differs)
			}
		})
	}
}

// TestARefusedSettingStillOwesItsReload: the error must not lose the mark, or
// the reload would never be sent once the annotation is set.
func TestARefusedSettingStillOwesItsReload(t *testing.T) {
	srv, c := controllertest.Client(t)
	cr := setting("Http", `{"usePermissiveCors": true}`, false)
	cr.Status.AtProvider.ReloadPending = true
	cr.SetManagementPolicies(xpv2.ManagementPolicies{xpv2.ManagementActionObserve, xpv2.ManagementActionUpdate})
	_, err := ext(c).Observe(context.Background(), cr)
	if want := fmt.Sprintf(errUnnamed, "Http"); err == nil || err.Error() != want {
		t.Errorf("Observe error = %v, want %q", err, want)
	}
	if !cr.Status.AtProvider.ReloadPending || srv.Reloads != 0 {
		t.Errorf("pending %t after %d reloads; want the reload still owed", cr.Status.AtProvider.ReloadPending, srv.Reloads)
	}
}

func TestCreateAdoptsWithoutWritingWhenNothingDiffers(t *testing.T) {
	srv, c := controllertest.Client(t)
	cr := setting("Http", `{"usePermissiveCors": false, "rateLimitAnonymous": {"count": 100}}`, false)
	if _, err := ext(c).Create(context.Background(), cr); err != nil {
		t.Fatalf("Create: %v", err)
	}
	if meta.GetExternalName(cr) != "Http" {
		t.Errorf("external name = %q, want Http", meta.GetExternalName(cr))
	}
	if sets(srv.Calls) != 0 || srv.Reloads != 0 {
		t.Errorf("adopting wrote to the server: calls %v, reloads %d", srv.Calls, srv.Reloads)
	}
}

func TestCreateSetsWhatDiffersKeepingUnmanagedKeysAndReloads(t *testing.T) {
	srv, c := controllertest.Client(t)
	cr := setting("Http", `{"rateLimitAnonymous": {"count": 50}}`, false)
	if _, err := ext(c).Create(context.Background(), cr); err != nil {
		t.Fatalf("Create: %v", err)
	}
	want := map[string]any{"count": float64(50), "period": "1m"}
	if got := srv.Singletons["Http"]["rateLimitAnonymous"]; !reflect.DeepEqual(got, want) {
		t.Errorf("rateLimitAnonymous = %v, want %v", got, want)
	}
	if srv.Reloads != 1 {
		t.Errorf("reloads = %d, want 1", srv.Reloads)
	}
	if cr.Status.AtProvider.Differs != nil {
		t.Errorf("differs after create = %v", cr.Status.AtProvider.Differs)
	}
}

func TestAnotherVariantReplacesTheWholeValue(t *testing.T) {
	srv, c := controllertest.Client(t)
	srv.Singletons["Http"]["auth"] = map[string]any{variantKey: "Value", "secret": "kept-out"}
	cr := setting("Http", `{"auth": {"@type": "EnvironmentVariable", "variableName": "HTTP_AUTH"}}`, true)
	if _, err := ext(c).Update(context.Background(), cr); err != nil {
		t.Fatalf("Update: %v", err)
	}
	want := map[string]any{variantKey: "EnvironmentVariable", "variableName": "HTTP_AUTH"}
	if got := srv.Singletons["Http"]["auth"]; !reflect.DeepEqual(got, want) {
		t.Errorf("auth = %v, want %v", got, want)
	}
}

func TestObserveNamesDriftWithoutItsValues(t *testing.T) {
	srv, c := controllertest.Client(t)
	srv.Singletons["Http"]["password"] = "live-secret"
	cr := setting("Http", `{"password": {"@type": "EnvironmentVariable", "variableName": "P"}, "usePermissiveCors": false}`, true)
	obs, err := ext(c).Observe(context.Background(), cr)
	if err != nil || !obs.ResourceExists || obs.ResourceUpToDate {
		t.Fatalf("Observe = %+v, %v; want existing and out of date", obs, err)
	}
	if obs.Diff != "properties password" || strings.Contains(obs.Diff, "live-secret") {
		t.Errorf("diff = %q", obs.Diff)
	}
	if sets(srv.Calls) != 0 {
		t.Errorf("Observe wrote: %v", srv.Calls)
	}
}

func TestObserveIsUpToDateWhenTheManagedPropertiesMatch(t *testing.T) {
	_, c := controllertest.Client(t)
	cr := setting("Http", `{"rateLimitAnonymous": {"period": "1m"}}`, true)
	obs, err := ext(c).Observe(context.Background(), cr)
	if err != nil || !obs.ResourceExists || !obs.ResourceUpToDate {
		t.Fatalf("Observe = %+v, %v; want up to date", obs, err)
	}
}

func TestRefusals(t *testing.T) {
	srv, c := controllertest.Client(t)
	ctx := context.Background()
	for _, value := range []string{`"off"`, `[]`, `null`, `{"id": "singleton"}`, `{"rateLimitAnonymous/count": 50}`, `{"a": 1} {"b": 2}`} {
		if _, err := ext(c).Observe(ctx, setting("Http", value, true)); err == nil {
			t.Errorf("Observe accepted value %s", value)
		}
	}
	cr := setting("Http", `{}`, false)
	meta.SetExternalName(cr, "Authentication")
	if _, err := ext(c).Observe(ctx, cr); err == nil {
		t.Error("Observe accepted an external name for another object")
	}
	if len(srv.Calls) != 0 {
		t.Errorf("refused resources reached the server: %v", srv.Calls)
	}

	srv.Refuse = []string{cors}
	_, err := ext(c).Update(ctx, setting("Http", `{"usePermissiveCors": true}`, true))
	if err == nil || !strings.Contains(err.Error(), "validationFailed") || strings.Contains(err.Error(), "secret value") {
		t.Errorf("Update error = %v, want validationFailed without the server's description", err)
	}
	if srv.Reloads != 0 {
		t.Error("reloaded after a refused update")
	}
}

func TestDeleteNeverCallsTheServer(t *testing.T) {
	srv, c := controllertest.Client(t)
	cr := setting("Http", `{"usePermissiveCors": true}`, true)
	if _, err := ext(c).Delete(context.Background(), cr); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if len(srv.Calls) != 0 {
		t.Errorf("Delete called %v", srv.Calls)
	}
}

func TestSubsetAndMerge(t *testing.T) {
	live := map[string]any{variantKey: "A", "x": float64(1), "y": map[string]any{"z": true}}
	if !subset("", map[string]any{"y": map[string]any{}}, live) || subset("", map[string]any{variantKey: "B"}, live) {
		t.Error("subset")
	}
	if !subset("", nil, nil) || subset("", "a", nil) {
		t.Error("subset treats a missing property as null")
	}
	got := merge("", map[string]any{"x": float64(2)}, live).(map[string]any)
	if got["x"] != float64(2) || got[variantKey] != "A" || got["y"] == nil {
		t.Errorf("merge kept = %v", got)
	}
	if got := merge("", map[string]any{variantKey: "B"}, live).(map[string]any); len(got) != 1 {
		t.Errorf("merge of another variant = %v", got)
	}
	if d := differing(map[string]any{"b": 1.0, "a": 1.0}, map[string]any{}); !slices.Equal(d, []string{"a", "b"}) {
		t.Errorf("differing = %v", d)
	}
}

func TestAFailedReloadStaysPendingUntilAReloadSucceeds(t *testing.T) {
	srv, c := controllertest.Client(t)
	ctx := context.Background()
	cr := setting("Http", `{"usePermissiveCors": true}`, false)
	srv.FailReload = true
	if _, err := ext(c).Create(ctx, cr); err == nil {
		t.Fatal("Create succeeded although the reload failed")
	}
	if !cr.Status.AtProvider.ReloadPending || meta.GetExternalName(cr) != "" {
		t.Fatalf("after a failed reload: pending %t, external name %q", cr.Status.AtProvider.ReloadPending, meta.GetExternalName(cr))
	}
	if srv.Singletons["Http"][cors] != true {
		t.Fatal("the server did not store the change")
	}

	// The stored value now matches the spec, but the reload is still owed.
	srv.FailReload = false
	if obs, err := ext(c).Observe(ctx, cr); err != nil || obs.ResourceExists {
		t.Fatalf("Observe = %+v, %v; want missing, so that Create runs again", obs, err)
	}
	if _, err := ext(c).Create(ctx, cr); err != nil {
		t.Fatalf("Create: %v", err)
	}
	if updates := slices.Index(srv.Calls, "x:Http/set"); srv.Reloads != 1 || updates < 0 || slices.Contains(srv.Calls[updates+1:], "x:Http/set") || cr.Status.AtProvider.ReloadPending {
		t.Errorf("after the retry: reloads %d, calls %v (want one update), pending %t", srv.Reloads, srv.Calls, cr.Status.AtProvider.ReloadPending)
	}
	if obs, err := ext(c).Observe(ctx, cr); err != nil || !obs.ResourceUpToDate {
		t.Errorf("Observe after the reload = %+v, %v; want up to date", obs, err)
	}
}

func TestAPendingReloadIsNotUpToDate(t *testing.T) {
	srv, c := controllertest.Client(t)
	ctx := context.Background()
	cr := setting("Http", `{"usePermissiveCors": false}`, true)
	cr.Status.AtProvider.ReloadPending = true
	obs, err := ext(c).Observe(ctx, cr)
	if err != nil || !obs.ResourceExists || obs.ResourceUpToDate || !strings.Contains(obs.Diff, "reload") {
		t.Fatalf("Observe = %+v, %v; want existing, out of date because of the reload", obs, err)
	}
	if _, err := ext(c).Update(ctx, cr); err != nil {
		t.Fatalf("Update: %v", err)
	}
	if srv.Reloads != 1 || slices.Contains(srv.Calls, "x:Http/set") || cr.Status.AtProvider.ReloadPending {
		t.Errorf("Update: reloads %d, calls %v (want the reload only), pending %t", srv.Reloads, srv.Calls, cr.Status.AtProvider.ReloadPending)
	}
}

func pauseFirstReadUntilSecond(srv *stalwarttest.Server) {
	secondRead := make(chan struct{})
	var reads atomic.Int32
	srv.BeforeGetAnswer = func() {
		switch reads.Add(1) {
		case 1:
			select {
			case <-secondRead:
			case <-time.After(300 * time.Millisecond):
			}
		case 2:
			close(secondRead)
		}
	}
}

// TestConcurrentSettingsKeepEachOthersKeys makes the reads of two Settings
// that manage different keys of one property interleave, when they can: the
// first read waits for the second. Without the per-object lock, both write
// back what they read and one change is lost.
// Each Update has its own client, as each reconcile does.
func TestConcurrentSettingsKeepEachOthersKeys(t *testing.T) {
	srv, c := controllertest.Client(t)
	pauseFirstReadUntilSecond(srv)
	a := setting("Http", `{"rateLimitAnonymous": {"count": 50}}`, true)
	b := setting("Http", `{"rateLimitAnonymous": {"period": "2m"}}`, true)
	var wg sync.WaitGroup
	errs := make([]error, 2)
	for i, cr := range []*v1alpha1.Setting{a, b} {
		client := c
		if i > 0 {
			client = newClient(t, srv)
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, errs[i] = ext(client).Update(context.Background(), cr)
		}()
	}
	wg.Wait()
	if errs[0] != nil || errs[1] != nil {
		t.Fatalf("Update errors: %v", errs)
	}
	want := map[string]any{"count": float64(50), "period": "2m"}
	if got := srv.Singletons["Http"]["rateLimitAnonymous"]; !reflect.DeepEqual(got, want) {
		t.Errorf("rateLimitAnonymous = %v, want %v: one Setting undid the other's change", got, want)
	}
}

func newClient(t *testing.T, srv *stalwarttest.Server) *stalwart.Client {
	t.Helper()
	c, err := stalwart.New(stalwart.Settings{ServerURL: srv.URL, AllowHTTP: true}, stalwarttest.Key)
	if err != nil {
		t.Fatalf("stalwart.New: %v", err)
	}
	return c
}

// TestARefusedUpdateDoesNotHoldUpAnOwedReload: a refused write stores nothing,
// so it must neither hold up a reload an earlier write owes nor leave a new
// one owed.
func TestARefusedUpdateDoesNotHoldUpAnOwedReload(t *testing.T) {
	srv, c := controllertest.Client(t)
	ctx := context.Background()
	srv.Refuse = []string{cors}
	cr := setting("Http", `{"usePermissiveCors": true}`, true)
	cr.Status.AtProvider.ReloadPending = true
	if _, err := ext(c).Update(ctx, cr); err == nil {
		t.Fatal("Update accepted a refused property")
	}
	if srv.Reloads != 1 || cr.Status.AtProvider.ReloadPending {
		t.Errorf("owed reload: reloads %d, pending %t; want 1, false", srv.Reloads, cr.Status.AtProvider.ReloadPending)
	}
	if want := []string{"x:Http/get", "x:Http/set", "x:Action/set"}; !slices.Equal(srv.Calls, want) {
		t.Errorf("calls %v, want %v: the owed reload after the refused update", srv.Calls, want)
	}
	if _, err := ext(c).Update(ctx, cr); err == nil {
		t.Fatal("Update accepted a refused property")
	}
	if srv.Reloads != 1 || cr.Status.AtProvider.ReloadPending {
		t.Errorf("after a refusal alone: reloads %d, pending %t; want no new reload", srv.Reloads, cr.Status.AtProvider.ReloadPending)
	}
}

func TestNumbersKeepTheirDigits(t *testing.T) {
	for _, tc := range []struct {
		a, b string
		want bool
	}{
		{"100", "100", true},
		{"100", "1e2", true},
		{"0.5", "5e-1", true},
		{"9007199254740993", "9007199254740992", false},
		{"18446744073709551615", "18446744073709551614", false},
		{"-1", "1", false},
		{"9007199254740993e0", "9007199254740992", false},
		{"9007199254740993e0", "9007199254740993", true},
		{"9007199254740993.0", "9007199254740992.0", false},
		{"1.50", "15e-1", true},
		{"1e1000", "1e1000", true},
		{"1e1000", "10e999", false},
	} {
		if got := equal(json.Number(tc.a), json.Number(tc.b)); got != tc.want {
			t.Errorf("equal(%s, %s) = %t, want %t", tc.a, tc.b, got, tc.want)
		}
	}
	// Both sides go through the decoders that Observe and set use.
	var live map[string]any
	if err := decode([]byte(`{"rateLimitAnonymous": {"count": 100, "period": 9007199254740993}}`), &live); err != nil {
		t.Fatal(err)
	}
	period, err := desired(apiextensionsv1.JSON{Raw: []byte(`{"rateLimitAnonymous": {"period": 9007199254740992}}`)})
	if err != nil {
		t.Fatal(err)
	}
	if differing(period, live) == nil {
		t.Error("a period one below the live one matched it")
	}
	want, err := desired(apiextensionsv1.JSON{Raw: []byte(`{"rateLimitAnonymous": {"count": 50}}`)})
	if err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(merge("rateLimitAnonymous", want["rateLimitAnonymous"], live["rateLimitAnonymous"]))
	if err != nil || string(b) != `{"count":50,"period":9007199254740993}` {
		t.Errorf("merged = %s, %v; want the live period's digits kept", b, err)
	}
}

// cors is the Http property most tests manage.
const cors = "usePermissiveCors"

// ext builds the external client as Setup does, with a status save that
// always succeeds.
func ext(c *stalwart.Client) managed.TypedExternalClient[*v1alpha1.Setting] {
	return NewExternal(c, nil, func(context.Context, *v1alpha1.Setting) error { return nil })
}

// TestTheMarkIsSavedBeforeTheWrite stands in for a crash right after the
// server stored a write and before its reload: only what was saved to the
// status survives, and a new provider reloads from it.
func TestTheMarkIsSavedBeforeTheWrite(t *testing.T) {
	srv, c := controllertest.Client(t)
	ctx := context.Background()
	var saved *v1alpha1.Setting
	save := func(_ context.Context, cr *v1alpha1.Setting) error {
		if slices.Contains(srv.Calls, "x:Http/set") {
			t.Error("the status was saved after the write")
		}
		saved = cr.DeepCopy()
		return nil
	}
	srv.FailReload = true
	_, _ = NewExternal(c, nil, save).Update(ctx, setting("Http", `{"usePermissiveCors": true}`, true))
	if saved == nil || !saved.Status.AtProvider.ReloadPending {
		t.Fatal("no pending reload was saved before the write")
	}

	srv.FailReload = false
	if obs, err := ext(c).Observe(ctx, saved); err != nil || obs.ResourceUpToDate {
		t.Fatalf("Observe after the crash = %+v, %v; want out of date", obs, err)
	}
	if _, err := ext(c).Update(ctx, saved); err != nil || srv.Reloads != 1 || saved.Status.AtProvider.ReloadPending {
		t.Errorf("Update after the crash: %v, reloads %d, pending %t; want one reload", err, srv.Reloads, saved.Status.AtProvider.ReloadPending)
	}
}

func TestNothingIsWrittenWhenTheMarkCannotBeSaved(t *testing.T) {
	srv, c := controllertest.Client(t)
	cr := setting("Http", `{"usePermissiveCors": true}`, true)
	fail := func(context.Context, *v1alpha1.Setting) error { return errors.New("conflict") }
	_, err := NewExternal(c, nil, fail).Update(context.Background(), cr)
	if err == nil || slices.Contains(srv.Calls, "x:Http/set") || srv.Reloads != 0 || cr.Status.AtProvider.ReloadPending {
		t.Errorf("Update = %v, calls %v, reloads %d, pending %t; want an error and nothing written", err, srv.Calls, srv.Reloads, cr.Status.AtProvider.ReloadPending)
	}
}

// TestAnOwedReloadWaitsWhenTheNewMarkCannotBeSaved: the save is only tried
// when the stored value differs from the spec, so a reload then would
// activate a value the spec no longer wants, such as one it withdrew. The
// mark stays, and the next reconcile writes the spec before it reloads.
func TestAnOwedReloadWaitsWhenTheNewMarkCannotBeSaved(t *testing.T) {
	srv, c := controllertest.Client(t)
	cr := setting("Http", `{"usePermissiveCors": true}`, true)
	cr.Status.AtProvider.ReloadPending = true
	fail := func(context.Context, *v1alpha1.Setting) error { return errors.New("conflict") }
	_, err := NewExternal(c, nil, fail).Update(context.Background(), cr)
	if err == nil || slices.Contains(srv.Calls, "x:Http/set") || srv.Reloads != 0 || !cr.Status.AtProvider.ReloadPending {
		t.Errorf("Update = %v, calls %v, reloads %d, pending %t; want an error, no write, no reload and the mark kept", err, srv.Calls, srv.Reloads, cr.Status.AtProvider.ReloadPending)
	}
}

// TestAnOwedReloadIsNotHeldUpByARefusedValue: Observe routes a pending reload
// to Update before it checks the value, so the reload is sent even when the
// new value is one the provider refuses.
func TestAnOwedReloadIsNotHeldUpByARefusedValue(t *testing.T) {
	srv, c := controllertest.Client(t)
	ctx := context.Background()
	cr := setting("Http", `{"rateLimitAnonymous/count": 50}`, true)
	cr.Status.AtProvider.ReloadPending = true
	obs, err := ext(c).Observe(ctx, cr)
	if err != nil || !obs.ResourceExists || obs.ResourceUpToDate {
		t.Fatalf("Observe = %+v, %v; want existing and out of date", obs, err)
	}
	if _, err := ext(c).Update(ctx, cr); err == nil {
		t.Fatal("Update accepted a property name with a slash")
	}
	if srv.Reloads != 1 || slices.Contains(srv.Calls, "x:Http/set") || cr.Status.AtProvider.ReloadPending {
		t.Errorf("calls %v, reloads %d, pending %t; want the owed reload and nothing written", srv.Calls, srv.Reloads, cr.Status.AtProvider.ReloadPending)
	}
	if _, err := ext(c).Observe(ctx, cr); err == nil {
		t.Error("Observe accepted a property name with a slash once nothing was owed")
	}
}

// TestACreateSavesTheMarkItClears: after Create, the managed reconciler puts
// back the status the API server holds, so a mark Create cleared only in
// memory would come back and cost a reload on every retry.
func TestACreateSavesTheMarkItClears(t *testing.T) {
	for name, tc := range map[string]struct {
		value         string
		refuse, owed  bool
		wantErr       bool
		wantReloads   int
		wantHTTPWrite bool
	}{
		"a successful write":               {value: `{"usePermissiveCors": true}`, wantReloads: 1, wantHTTPWrite: true},
		"a refused write":                  {value: `{"usePermissiveCors": true}`, refuse: true, wantErr: true, wantHTTPWrite: true},
		"an owed reload, then a bad value": {value: `{"rateLimitAnonymous/count": 50}`, owed: true, wantErr: true, wantReloads: 1},
	} {
		t.Run(name, func(t *testing.T) {
			srv, c := controllertest.Client(t)
			if tc.refuse {
				srv.Refuse = []string{cors}
			}
			cr := setting("Http", tc.value, false)
			cr.Status.AtProvider.ReloadPending = tc.owed
			stored := *cr.Status.DeepCopy()
			save := func(_ context.Context, cr *v1alpha1.Setting) error {
				stored = *cr.Status.DeepCopy()
				return nil
			}
			_, err := NewExternal(c, nil, save).Create(context.Background(), cr)
			if (err != nil) != tc.wantErr || srv.Reloads != tc.wantReloads || slices.Contains(srv.Calls, "x:Http/set") != tc.wantHTTPWrite {
				t.Fatalf("Create = %v, reloads %d, calls %v", err, srv.Reloads, srv.Calls)
			}
			cr.Status = stored
			if cr.Status.AtProvider.ReloadPending {
				t.Error("the stored status still owes a reload")
			}
		})
	}
}

// TestAPendingReloadStillShowsDrift: a pending reload does not hide which
// properties differ, so an Observe-only Setting keeps showing drift.
func TestAPendingReloadStillShowsDrift(t *testing.T) {
	_, c := controllertest.Client(t)
	cr := setting("Http", `{"usePermissiveCors": true}`, true)
	cr.SetManagementPolicies(xpv2.ManagementPolicies{xpv2.ManagementActionObserve})
	cr.Status.AtProvider.ReloadPending = true
	obs, err := ext(c).Observe(context.Background(), cr)
	if err != nil || obs.ResourceUpToDate || !reflect.DeepEqual(cr.Status.AtProvider.Differs, []string{cors}) || !cr.Status.AtProvider.ReloadPending {
		t.Errorf("Observe = %+v, %v, status %+v; want the differing property and the pending reload", obs, err, cr.Status.AtProvider)
	}
}

// TestAPendingReloadReportsAFailedReadWhenItCannotWrite: a failed read is
// passed over only when the reconciler will call the method that sends the
// reload: Update for a Setting with an external name, Create for one without.
func TestAPendingReloadReportsAFailedReadWhenItCannotWrite(t *testing.T) {
	o, cr8, up := xpv2.ManagementActionObserve, xpv2.ManagementActionCreate, xpv2.ManagementActionUpdate
	for name, tc := range map[string]struct {
		named    bool
		policies xpv2.ManagementPolicies
		wantErr  bool
	}{
		"observe only":                      {named: true, policies: xpv2.ManagementPolicies{o}, wantErr: true},
		"existing, create but no update":    {named: true, policies: xpv2.ManagementPolicies{o, cr8}, wantErr: true},
		"missing, observe only":             {named: false, policies: xpv2.ManagementPolicies{o}, wantErr: true},
		"missing, update but no create":     {named: false, policies: xpv2.ManagementPolicies{o, up}, wantErr: true},
		"existing, update":                  {named: true, policies: xpv2.ManagementPolicies{o, up}},
		"missing, create":                   {named: false, policies: xpv2.ManagementPolicies{o, cr8}},
		"existing, all":                     {named: true, policies: xpv2.ManagementPolicies{xpv2.ManagementActionAll}},
		"existing, the default (no policy)": {named: true},
	} {
		t.Run(name, func(t *testing.T) {
			srv, c := controllertest.Client(t)
			cr := setting("Http", `{"rateLimitAnonymous/count": 50}`, tc.named)
			cr.Status.AtProvider.ReloadPending = true
			cr.SetManagementPolicies(tc.policies)
			if _, err := ext(c).Observe(context.Background(), cr); (err != nil) != tc.wantErr {
				t.Errorf("Observe error = %v, want an error: %t", err, tc.wantErr)
			}
			if srv.Reloads != 0 {
				t.Errorf("reloads %d; Observe never reloads", srv.Reloads)
			}
		})
	}
}

// TestARevertIsNeverActivatedOnItsOwn: when the spec withdraws a change that
// is stored but not yet reloaded, set writes the spec's values first and then
// reloads once, so the withdrawn change never serves on its own.
func TestARevertIsNeverActivatedOnItsOwn(t *testing.T) {
	srv, c := controllertest.Client(t)
	srv.Singletons["Http"][cors] = true // stored, never reloaded
	cr := setting("Http", `{"usePermissiveCors": false}`, true)
	cr.Status.AtProvider.ReloadPending = true
	if _, err := ext(c).Update(context.Background(), cr); err != nil {
		t.Fatalf("Update: %v", err)
	}
	if want := []string{"x:Http/get", "x:Http/set", "x:Action/set"}; !slices.Equal(srv.Calls, want) || cr.Status.AtProvider.ReloadPending {
		t.Errorf("calls %v, pending %t; want %v: one reload, after the write", srv.Calls, cr.Status.AtProvider.ReloadPending, want)
	}
}

// TestSettingsOfDifferentObjectsNeverOverlap: Stalwart builds a reload from
// the settings it reads when the reload starts, so two Settings must not
// interleave even when they manage different objects. The first read waits
// for a second one, which only an overlap can send.
func TestSettingsOfDifferentObjectsNeverOverlap(t *testing.T) {
	srv, _ := controllertest.Client(t)
	srv.Singletons["Authentication"] = map[string]any{"maxFailedAttempts": float64(3)}
	pauseFirstReadUntilSecond(srv)
	a := setting("Http", `{"usePermissiveCors": true}`, true)
	b := setting("Authentication", `{"maxFailedAttempts": 5}`, true)
	var wg sync.WaitGroup
	for _, cr := range []*v1alpha1.Setting{a, b} {
		// newClient may call t.Fatalf, which only the test's own goroutine may.
		client := newClient(t, srv)
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := ext(client).Update(context.Background(), cr); err != nil {
				t.Errorf("Update %s: %v", cr.Spec.ForProvider.Object, err)
			}
		}()
	}
	wg.Wait()
	srv.Lock()
	defer srv.Unlock()
	if len(srv.Calls) != 6 {
		t.Fatalf("calls %v, want two reads, writes and reloads", srv.Calls)
	}
	for i := 0; i < 6; i += 3 {
		object := strings.TrimSuffix(srv.Calls[i], "/get")
		if want := []string{object + "/get", object + "/set", "x:Action/set"}; !slices.Equal(srv.Calls[i:i+3], want) {
			t.Errorf("calls %v: the Settings interleaved", srv.Calls)
		}
	}
}

func TestAnArrayIsComparedAndReplacedWhole(t *testing.T) {
	live := map[string]any{"a": []any{map[string]any{"k": "v", "extra": true}}}
	want := map[string]any{"a": []any{map[string]any{"k": "v"}}}
	if subset("", want, live) {
		t.Error("an array item that leaves out a live key matched")
	}
	got := merge("a", want["a"], live["a"]).([]any)
	if len(got) != 1 || len(got[0].(map[string]any)) != 1 {
		t.Errorf("merge of an array = %v, want the spec's array whole", got)
	}
}

// TestOnlyAnErrorThatStoredNothingIsARefusal: a refusal lets the reload mark
// go, so it must cover only answers that promise the server stored nothing.
// Stalwart decides a SetError before it writes; a method error can come after.
func TestOnlyAnErrorThatStoredNothingIsARefusal(t *testing.T) {
	for name, tc := range map[string]struct {
		err            error
		refused, reply bool
	}{
		"a refused property":   {&stalwart.SetError{Type: "invalidProperties"}, true, true},
		"a wrapped refusal":    {fmt.Errorf("update: %w", &stalwart.SetError{Type: "invalidProperties"}), true, true},
		"a method error":       {&stalwart.MethodError{Type: "invalidArguments"}, false, true},
		"a wrapped serverFail": {fmt.Errorf("update: %w", &stalwart.MethodError{Type: "serverFail"}), false, true},
		"a partial failure":    {&stalwart.MethodError{Type: "serverPartialFail"}, false, true},
		"a malformed error":    {&stalwart.MethodError{Type: "unknown"}, false, true},
		"a transport error":    {errors.New("connection reset"), false, false},
	} {
		if got := refused(tc.err); got != tc.refused {
			t.Errorf("%s: refused = %t, want %t", name, got, tc.refused)
		}
		if got := answered(tc.err); got != tc.reply {
			t.Errorf("%s: answered = %t, want %t", name, got, tc.reply)
		}
	}
}

// TestAWaitingWriteGivesUpWhenItsContextEnds: a reconcile that waits for
// another Setting's write must end at its own deadline, and then send nothing.
func TestAWaitingWriteGivesUpWhenItsContextEnds(t *testing.T) {
	srv, c := controllertest.Client(t)
	writes <- struct{}{}
	defer func() { <-writes }()
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := ext(c).Update(ctx, setting("Http", `{"usePermissiveCors": true}`, true))
		done <- err
	}()
	select {
	case err := <-done:
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("Update error = %v, want the context's deadline", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Update kept waiting for the lock after its context ended")
	}
	if len(srv.Calls) != 0 {
		t.Errorf("calls %v, want none: the write gave up", srv.Calls)
	}
}

// TestANestedVariantReplacesOnlyItsObject: merge keeps the keys of every level
// whose @type matches, and replaces whole only the nested object whose @type
// differs, as docs/settings.md says.
func TestANestedVariantReplacesOnlyItsObject(t *testing.T) {
	live := map[string]any{"x": "old", "y": "kept", "inner": map[string]any{"@type": "A", "k": "1", "j": "dropped"}}
	want := map[string]any{"x": "new", "inner": map[string]any{"@type": "B", "k": "2"}}
	got := merge("", want, live)
	wantMerged := map[string]any{"x": "new", "y": "kept", "inner": map[string]any{"@type": "B", "k": "2"}}
	if !reflect.DeepEqual(got, wantMerged) {
		t.Errorf("merge = %v, want %v", got, wantMerged)
	}
}

// TestAMethodErrorAfterAStoredWriteStillReloads: Stalwart can answer a /set
// with a method error after it stored the update (it fails while clearing its
// caches), or with an answer the client cannot use, so the provider must keep
// the reload owed and send it at once.
func TestAMethodErrorAfterAStoredWriteStillReloads(t *testing.T) {
	for name, garble := range map[string]func(*stalwarttest.Server){
		"a method error":     func(s *stalwarttest.Server) { s.FailAfterSet = "serverFail" },
		"an unusable answer": func(s *stalwarttest.Server) { s.GarbleAfterSet = true },
	} {
		srv, c := controllertest.Client(t)
		garble(srv)
		cr := setting("Http", `{"usePermissiveCors": true}`, true)
		if _, err := ext(c).Update(context.Background(), cr); err == nil {
			t.Fatalf("%s: Update reported success", name)
		}
		if got := srv.Singletons["Http"]["usePermissiveCors"]; got != true {
			t.Fatalf("%s: usePermissiveCors = %v; the fake did not store the update", name, got)
		}
		if srv.Reloads != 1 || cr.Status.AtProvider.ReloadPending {
			t.Errorf("%s: reloads %d, pending %t; want 1, false: the stored change was left inactive", name, srv.Reloads, cr.Status.AtProvider.ReloadPending)
		}
	}
}

// TestAnOwedReloadThatCanBeSentSkipsTheRead: the reconcile has one deadline,
// so while a reload is owed and set may send it, Observe calls the server not
// at all and leaves the time to set.
func TestAnOwedReloadThatCanBeSentSkipsTheRead(t *testing.T) {
	srv, c := controllertest.Client(t)
	cr := setting("Http", `{"usePermissiveCors": true}`, true)
	cr.Status.AtProvider.ReloadPending = true
	obs, err := ext(c).Observe(context.Background(), cr)
	if err != nil || !obs.ResourceExists || obs.ResourceUpToDate || len(srv.Calls) != 0 {
		t.Errorf("Observe = %+v, %v after calls %v; want out of date, with no call", obs, err, srv.Calls)
	}
}

// TestAReadThatStallsLeavesTimeForAnOwedReload: the read and the reload share
// the reconcile's deadline, so while a reload is owed the read gives up early
// enough for the reload to be sent.
func TestAReadThatStallsLeavesTimeForAnOwedReload(t *testing.T) {
	old := reloadReserve
	reloadReserve = 400 * time.Millisecond
	defer func() { reloadReserve = old }()
	srv, c := controllertest.Client(t)
	srv.BeforeGetAnswer = func() { time.Sleep(700 * time.Millisecond) }
	cr := setting("Http", `{"usePermissiveCors": true}`, true)
	cr.Status.AtProvider.ReloadPending = true
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	if _, err := ext(c).Update(ctx, cr); err == nil {
		t.Fatal("Update reported success after a read that stalled")
	}
	if srv.Reloads != 1 || cr.Status.AtProvider.ReloadPending {
		t.Errorf("reloads %d, pending %t; want 1, false: the read used the whole deadline", srv.Reloads, cr.Status.AtProvider.ReloadPending)
	}
}

func TestAnExpressionsBranchesAreComparedAndReplacedWhole(t *testing.T) {
	const route, match = "route", "match"
	branch := map[string]any{"if": "true", "then": "true"}
	live := map[string]any{route: map[string]any{"else": "false", match: map[string]any{"0": branch}, "native": true}}
	for name, declared := range map[string]map[string]any{
		"no branch":      {},
		"another branch": {"1": branch},
	} {
		want := map[string]any{route: map[string]any{"else": "false", match: declared}}
		if d := differing(want, live); !slices.Equal(d, []string{route}) {
			t.Errorf("%s: differing = %v, want the property with the extra live branch", name, d)
		}
		got := merge(route, want[route], live[route]).(map[string]any)
		if !reflect.DeepEqual(got[match], any(declared)) || got["native"] != true {
			t.Errorf("%s: merge = %v, want the spec's branches whole and the native key kept", name, got)
		}
	}
	// Every declared branch is live, and the server has one more.
	one := map[string]any{route: map[string]any{"else": "false", match: map[string]any{"0": branch}}}
	more := map[string]any{route: map[string]any{"else": "false", match: map[string]any{"0": branch, "1": branch}, "native": true}}
	if d := differing(one, more); !slices.Equal(d, []string{route}) {
		t.Errorf("an extra live branch: differing = %v, want the property", d)
	}
	got := merge(route, one[route], more[route]).(map[string]any)
	if !reflect.DeepEqual(got[match], any(map[string]any{"0": branch})) || got["native"] != true {
		t.Errorf("an extra live branch: merge = %v, want the spec's branches whole and the native key kept", got)
	}
	same := map[string]any{route: map[string]any{match: map[string]any{"0": branch}}}
	if d := differing(same, live); d != nil {
		t.Errorf("differing = %v, want none: the branches are equal and the other keys are not managed", d)
	}
}

// observer returns an external client of its own, as each reconcile has,
// for a server that answers every request with handler.
func observer(t *testing.T, url string) managed.TypedExternalClient[*v1alpha1.Setting] {
	t.Helper()
	c, err := stalwart.New(stalwart.Settings{ServerURL: url, AllowHTTP: true}, stalwarttest.Key)
	if err != nil {
		t.Fatalf("stalwart.New: %v", err)
	}
	return ext(c)
}

func TestChecksReachTheServerOneAtATime(t *testing.T) {
	var now, most, served atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		served.Add(1)
		n := now.Add(1)
		for {
			m := most.Load()
			if n <= m || most.CompareAndSwap(m, n) {
				break
			}
		}
		time.Sleep(5 * time.Millisecond)
		now.Add(-1)
		w.WriteHeader(http.StatusBadRequest)
	}))
	defer srv.Close()
	var wg sync.WaitGroup
	errs := make(chan error, 8)
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := observer(t, srv.URL).Observe(context.Background(), setting("Http", `{"usePermissiveCors": true}`, true))
			errs <- err
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		var ae *stalwart.AnswerError
		if !errors.As(err, &ae) {
			t.Errorf("a check's error = %v, want the server's refusal", err)
		}
	}
	if most.Load() != 1 || served.Load() != 8 {
		t.Errorf("the server saw %d checks at once and %d in all, want 1 and 8", most.Load(), served.Load())
	}
}

func TestACheckWaitingForItsTurnReturnsWhenItsContextEnds(t *testing.T) {
	entered, release := make(chan struct{}), make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		close(entered)
		<-release
		w.WriteHeader(http.StatusBadRequest)
	}))
	defer srv.Close()
	cr := func() *v1alpha1.Setting { return setting("Http", `{"usePermissiveCors": true}`, true) }
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = observer(t, srv.URL).Observe(context.Background(), cr())
	}()
	// Release the first check on every way out, so a failure does not wait
	// for the client's timeout.
	defer func() { close(release); <-done }()
	<-entered
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	waited := make(chan error, 1)
	go func() {
		_, err := observer(t, srv.URL).Observe(ctx, cr())
		waited <- err
	}()
	// Far below the first check's timeout: a caller that could only return
	// once the slot is free would not answer in time.
	select {
	case err := <-waited:
		if !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), "were not read") {
			t.Errorf("the waiting check's error = %v, want its deadline and that nothing was read", err)
		}
	case <-time.After(5 * time.Second):
		t.Error("the waiting check did not return at its deadline while the first was in flight")
	}
}

func TestAWriteDoesNotWaitForAChecksTurn(t *testing.T) {
	srv, c := controllertest.Client(t)
	reads <- struct{}{}
	defer func() { <-reads }()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := ext(c).Update(ctx, setting("Http", `{"usePermissiveCors": true}`, true)); err != nil {
		t.Fatalf("Update while a check holds its turn: %v", err)
	}
	if !slices.Contains(srv.Calls, "x:Http/set") {
		t.Errorf("calls %v, want the write sent", srv.Calls)
	}
}

// TestASetIsComparedAndReplacedWhole covers the sets of the management API:
// objects whose keys are the members and whose values are all true.
func TestASetIsComparedAndReplacedWhole(t *testing.T) {
	const trusted = "proxyTrustedNetworks"
	members := func(names ...string) map[string]any {
		s := map[string]any{}
		for _, n := range names {
			s[n] = true
		}
		return s
	}
	for name, tc := range map[string]struct {
		want, live map[string]any
		differs    bool
	}{
		"the same members":        {members("a", "b"), members("b", "a"), false},
		"both empty":              {members(), members(), false},
		"an extra live member":    {members("a"), members("a", "b"), true},
		"a member where none may": {members(), members("a"), true},
		"a missing member":        {members("a"), members(), true},
	} {
		want, live := map[string]any{trusted: tc.want}, map[string]any{trusted: tc.live}
		if got := len(differing(want, live)) != 0; got != tc.differs {
			t.Errorf("%s: differs = %v, want %v", name, got, tc.differs)
		}
		if got := merge(trusted, tc.want, tc.live); !reflect.DeepEqual(got, any(tc.want)) {
			t.Errorf("%s: merge = %v, want exactly the spec's members %v", name, got, tc.want)
		}
	}
}

// TestAnObjectOfSwitchesIsNotASet covers an object that holds only true
// switches after the provider's own write: the next reconcile must still
// leave the switch alone that the spec does not name.
func TestAnObjectOfSwitchesIsNotASet(t *testing.T) {
	want := map[string]any{"switches": map[string]any{"enable": true}}
	live := map[string]any{"switches": map[string]any{"enable": false, "keep": true}}
	stored := map[string]any{"switches": merge("switches", want["switches"], live["switches"])}
	if both := map[string]any{"enable": true, "keep": true}; !reflect.DeepEqual(stored["switches"], any(both)) {
		t.Fatalf("first write = %v, want %v", stored["switches"], both)
	}
	if d := differing(want, stored); len(d) != 0 {
		t.Errorf("second reconcile: differing = %v, want none", d)
	}
}
