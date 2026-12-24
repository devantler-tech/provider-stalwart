// SPDX-FileCopyrightText: 2026 The devantler-tech Authors and The Crossplane Authors
//
// SPDX-License-Identifier: Apache-2.0

package setting

import (
	"context"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/crossplane/crossplane-runtime/v2/pkg/reconciler/managed"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/devantler-tech/provider-stalwart/apis/v1alpha1"
	"github.com/devantler-tech/provider-stalwart/internal/clients/stalwart"
	"github.com/devantler-tech/provider-stalwart/internal/controller/controllertest"
)

const (
	routeType   = "MtaRoute"
	loginName   = "authUsername"
	loginSecret = "relay-login"
	loginText   = "private-login"
	loginSpace  = "mail"
	loginKey    = "username"
	aliasesKey  = "aliases"
	domainType  = "Domain"
	domainName  = "example.com"
)

// aliased is an account whose aliases a Secret fills, with the domain's ID.
func aliased(value string) *v1alpha1.Setting {
	cr := setting("Account", value, true)
	cr.SetNamespace(loginSpace)
	p := &cr.Spec.ForProvider
	p.Match = map[string]v1alpha1.MatchValue{nameKey: "hello"}
	p.SecretRefs = []v1alpha1.SecretRef{{Property: aliasesKey, Name: loginSecret, Key: loginKey, Format: v1alpha1.SecretFormatJSON}}
	p.References = []v1alpha1.Reference{{Property: aliasesKey, Placeholder: "MAIL_DOMAIN", Object: domainType, Match: map[string]v1alpha1.MatchValue{nameKey: domainName}}}
	return cr
}

// withLogin builds the external client with a Secret that holds text, in
// namespace.
func withLogin(c *stalwart.Client, namespace string, text []byte) managed.TypedExternalClient[*v1alpha1.Setting] {
	secrets := fake.NewClientBuilder().WithObjects(&corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: loginSecret},
		Data:       map[string][]byte{loginKey: text},
	}).Build()
	return NewExternal(c, secrets, func(context.Context, *v1alpha1.Setting) error { return nil })
}

func relay(value string) *v1alpha1.Setting {
	cr := setting(routeType, value, true)
	cr.SetNamespace(loginSpace)
	cr.Spec.ForProvider.Match = map[string]v1alpha1.MatchValue{nameKey: "relay"}
	cr.Spec.ForProvider.SecretRefs = []v1alpha1.SecretRef{{Property: loginName, Name: loginSecret, Key: loginKey}}
	return cr
}

func TestASecretFillsAProperty(t *testing.T) {
	srv, c := controllertest.Client(t)
	srv.Keyed = map[string]map[string]map[string]any{routeType: {"r1": {nameKey: "relay", loginName: "old"}}}
	ctx := context.Background()
	cr := relay(`{}`)
	for _, text := range []string{loginText, "rotated"} {
		e := withLogin(c, loginSpace, []byte(text))
		obs, err := e.Observe(ctx, cr)
		if err != nil || obs.ResourceUpToDate || !slices.Equal(cr.Status.AtProvider.Differs, []string{loginName}) || strings.Contains(obs.Diff, text) {
			t.Fatalf("Observe = %+v, %v, differs %v; want only the name %s", obs, err, cr.Status.AtProvider.Differs, loginName)
		}
		if _, err := e.Update(ctx, cr); err != nil {
			t.Fatalf("Update: %v", err)
		}
		if got := srv.Keyed[routeType]["r1"][loginName]; got != text {
			t.Fatalf("the server holds %v, want the Secret's text", got)
		}
		if obs, err := e.Observe(ctx, cr); err != nil || !obs.ResourceUpToDate {
			t.Fatalf("Observe after the write = %+v, %v; want up to date", obs, err)
		}
	}
}

// Aliases are an object keyed by number, whose entries hold a domain's ID.
func TestASecretFillsAStructuredProperty(t *testing.T) {
	const text = `{"0": {"name": "private-alias", "domainId": "MAIL_DOMAIN"}}`
	alias := func(name, domain string) map[string]any { return map[string]any{nameKey: name, "domainId": domain} }
	srv, c := controllertest.Client(t)
	ctx := context.Background()
	cr := aliased(`{}`)
	e := withLogin(c, loginSpace, []byte(text))
	for name, live := range map[string]any{
		"missing":       nil,
		"another":       map[string]any{"0": alias("other", "d1")},
		"another's ID":  map[string]any{"0": alias("private-alias", "d2")},
		"one too many":  map[string]any{"0": alias("private-alias", "d1"), "1": alias("extra", "d1")},
		"none declared": map[string]any{},
	} {
		srv.Keyed = map[string]map[string]map[string]any{
			"Account":  {"a1": {nameKey: "hello", aliasesKey: live}},
			domainType: {"d1": {nameKey: domainName}, "d2": {nameKey: "example.org"}},
		}
		obs, err := e.Observe(ctx, cr)
		if err != nil || obs.ResourceUpToDate || !slices.Equal(cr.Status.AtProvider.Differs, []string{aliasesKey}) || strings.Contains(obs.Diff, "private-alias") {
			t.Fatalf("%s: Observe = %+v, %v, differs %v; want only the name %s", name, obs, err, cr.Status.AtProvider.Differs, aliasesKey)
		}
		if _, err := e.Update(ctx, cr); err != nil {
			t.Fatalf("%s: Update: %v", name, err)
		}
		if got := srv.Keyed["Account"]["a1"][aliasesKey]; !reflect.DeepEqual(got, map[string]any{"0": alias("private-alias", "d1")}) {
			t.Fatalf("%s: the server holds %v, want the Secret's aliases with the domain's ID", name, got)
		}
		if obs, err := e.Observe(ctx, cr); err != nil || !obs.ResourceUpToDate {
			t.Fatalf("%s: Observe after the write = %+v, %v; want up to date", name, obs, err)
		}
	}
}

// An account without aliases has no place for the domain's ID.
func TestAnEmptyPropertyNeedsNoPlaceholder(t *testing.T) {
	srv, c := controllertest.Client(t)
	ctx := context.Background()
	cr := aliased(`{"locale": "da"}`)
	srv.Keyed = map[string]map[string]map[string]any{
		"Account":  {"a1": {nameKey: "hello", "locale": "da", aliasesKey: map[string]any{"0": map[string]any{nameKey: "extra"}}}},
		domainType: {"d1": {nameKey: domainName}},
	}
	e := withLogin(c, loginSpace, []byte(`{}`))
	if obs, err := e.Observe(ctx, cr); err != nil || obs.ResourceUpToDate || !slices.Equal(cr.Status.AtProvider.Differs, []string{aliasesKey}) {
		t.Fatalf("Observe = %+v, %v, differs %v; want only %s", obs, err, cr.Status.AtProvider.Differs, aliasesKey)
	}
	if _, err := e.Update(ctx, cr); err != nil {
		t.Fatalf("Update: %v", err)
	}
	if obs, err := e.Observe(ctx, cr); err != nil || !obs.ResourceUpToDate {
		t.Fatalf("Observe after the write = %+v, %v; want up to date", obs, err)
	}
	// A value that is not empty must still have the placeholder.
	if _, err := withLogin(c, loginSpace, []byte(`{"0": {}}`)).Observe(ctx, cr); err == nil || !strings.Contains(err.Error(), "placeholder") {
		t.Errorf("Observe without the placeholder = %v, want an error", err)
	}
}

func TestOnlyAnObjectOrArrayIsStructured(t *testing.T) {
	for _, text := range []string{loginText, `"private-login"`, `null`, `7`, `{"private-login"`, `{} {}`} {
		_, c := controllertest.Client(t)
		cr := relay(`{}`)
		cr.Spec.ForProvider.SecretRefs[0].Format = v1alpha1.SecretFormatJSON
		_, err := withLogin(c, loginSpace, []byte(text)).Observe(context.Background(), cr)
		if err == nil || !strings.Contains(err.Error(), "does not hold one JSON object or array") || strings.Contains(err.Error(), loginText) {
			t.Errorf("%s: Observe = %v, want an error without the text", text, err)
		}
	}
	for _, text := range []string{`{}`, `[]`} {
		if _, ok := structured([]byte(text)); !ok {
			t.Errorf("%s is refused", text)
		}
	}
}

func TestAnUnusableSecretWritesNothing(t *testing.T) {
	for name, tc := range map[string]struct {
		namespace, key, value, want string
		text                        []byte
	}{
		"another namespace": {"other", loginKey, `{}`, "cannot read the Secret", []byte(loginText)},
		"no such key":       {loginSpace, "user", `{}`, "has no text", []byte(loginText)},
		"empty":             {loginSpace, loginKey, `{}`, "has no text", nil},
		"not text":          {loginSpace, loginKey, `{}`, "has no text", []byte{0xff}},
		"also in value":     {loginSpace, loginKey, `{"authUsername": "x"}`, "more than one of", []byte(loginText)},
	} {
		srv, c := controllertest.Client(t)
		srv.Keyed = map[string]map[string]map[string]any{routeType: {"r1": {nameKey: "relay", loginName: "old"}}}
		e := withLogin(c, tc.namespace, tc.text)
		cr := relay(tc.value)
		cr.Spec.ForProvider.SecretRefs[0].Key = tc.key
		cr.Status.AtProvider.ReloadPending = true // An owed reload must wait too.
		_, err := e.Update(context.Background(), cr)
		if err == nil || !strings.Contains(err.Error(), tc.want) || strings.Contains(err.Error(), loginText) {
			t.Errorf("%s: Update = %v, want an error with %q and without the text", name, err, tc.want)
		}
		if srv.Keyed[routeType]["r1"][loginName] != "old" || srv.Reloads != 0 {
			t.Errorf("%s: something was written or reloaded", name)
		}
	}
}

// changing is a reader whose Secret changes after every read.
type changing struct {
	client.Reader
	reads int
}

func (c *changing) Get(_ context.Context, _ client.ObjectKey, obj client.Object, _ ...client.GetOption) error {
	c.reads++
	text := []byte(strconv.Itoa(c.reads))
	obj.(*corev1.Secret).Data = map[string][]byte{loginKey: text, "host": text}
	return nil
}

func TestPropertiesFromOneSecretShareItsVersion(t *testing.T) {
	e := &external{secrets: &changing{}}
	want := map[string]any{}
	refs := []v1alpha1.SecretRef{
		{Property: loginName, Name: loginSecret, Key: loginKey},
		{Property: "address", Name: loginSecret, Key: "host"},
	}
	if err := e.fromSecrets(context.Background(), loginSpace, refs, want); err != nil || want[loginName] != want["address"] {
		t.Errorf("fromSecrets = %v, %v; want both from one version", want, err)
	}
}
