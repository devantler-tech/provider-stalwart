// SPDX-FileCopyrightText: 2026 The devantler-tech Authors and The Crossplane Authors
//
// SPDX-License-Identifier: Apache-2.0

package setting

import (
	"context"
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
)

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
