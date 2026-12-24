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

	"github.com/devantler-tech/provider-stalwart/apis/v1alpha1"
	"github.com/devantler-tech/provider-stalwart/internal/clients/stalwart"
	"github.com/devantler-tech/provider-stalwart/internal/clients/stalwart/stalwarttest"
	"github.com/devantler-tech/provider-stalwart/internal/controller/controllertest"
)

const (
	certificateType = "Certificate"
	certificateSet  = "x:Certificate/set"
	certificateFile = "/etc/tls/tls.crt"
	certificateName = `{"certificate.@type": "File", "certificate.filePath": "/etc/tls/tls.crt"}`
	keyFile         = `{"privateKey": {"@type": "File", "filePath": "/etc/tls/tls.key"}}`
)

func fileAt(path string) map[string]any {
	return map[string]any{variantKey: "File", "filePath": path}
}

// certificates starts a fake server with two certificates, which only a
// nested property tells apart.
func certificates(t *testing.T) (*stalwarttest.Server, *stalwart.Client) {
	t.Helper()
	srv, c := controllertest.Client(t)
	srv.Singletons[systemType] = map[string]any{"defaultCertificateId": nil}
	srv.Keyed = map[string]map[string]map[string]any{certificateType: {
		"c1": {"certificate": fileAt("/etc/old/tls.crt"), "privateKey": fileAt("/etc/old/tls.key")},
		"c2": {"certificate": fileAt(certificateFile), "privateKey": fileAt("/etc/tls/tls.key")},
	}}
	return srv, c
}

func certificate(match, value string) *v1alpha1.Setting {
	cr := matched(match, value)
	cr.Spec.ForProvider.Object = certificateType
	cr.Annotations["crossplane.io/external-name"] = certificateType
	return cr
}

func TestAMatchCanNameANestedProperty(t *testing.T) {
	_, c := certificates(t)
	obs, err := ext(c).Observe(context.Background(), certificate(certificateName, keyFile))
	if err != nil || !obs.ResourceExists || !obs.ResourceUpToDate {
		t.Errorf("Observe = %+v, %v, want the second certificate, up to date", obs, err)
	}
}

func TestANestedMatchIsPartOfTheObjectItCreates(t *testing.T) {
	srv, c := certificates(t)
	delete(srv.Keyed[certificateType], "c2")
	cr := certificate(certificateName, keyFile)
	if _, err := ext(c).Create(context.Background(), cr); err != nil {
		t.Fatalf("Create: %v", err)
	}
	want := map[string]any{"certificate": fileAt(certificateFile), "privateKey": fileAt("/etc/tls/tls.key")}
	if got := srv.Keyed[certificateType]["n1"]; !reflect.DeepEqual(got, want) {
		t.Errorf("created %v, want %v", srv.Keyed[certificateType], want)
	}
}

// TestAValueCanAddToTheObjectMatchLooksIn: both set properties of certificate.
func TestAValueCanAddToTheObjectMatchLooksIn(t *testing.T) {
	srv, c := certificates(t)
	delete(srv.Keyed[certificateType], "c2")
	cr := certificate(certificateName, `{"certificate": {"note": "x"}}`)
	if _, err := ext(c).Create(context.Background(), cr); err != nil {
		t.Fatalf("Create: %v", err)
	}
	want := fileAt(certificateFile)
	want["note"] = "x"
	if got := srv.Keyed[certificateType]["n1"]["certificate"]; !reflect.DeepEqual(got, want) {
		t.Errorf("created certificate %v, want %v", got, want)
	}
}

func TestAReferenceCanMatchANestedProperty(t *testing.T) {
	_, c := certificates(t)
	cr := referring(`{}`, `{"certificate.filePath": "/etc/tls/tls.crt"}`)
	r := &cr.Spec.ForProvider.References[0]
	r.Property, r.Object = "defaultCertificateId", certificateType
	ctx := context.Background()
	if _, err := ext(c).Update(ctx, cr); err != nil {
		t.Fatalf("Update: %v", err)
	}
	if obs, err := ext(c).Observe(ctx, cr); err != nil || !obs.ResourceUpToDate {
		t.Errorf("Observe = %+v, %v, want up to date", obs, err)
	}
}

// TestAnUnclearNestedMatchWritesNothing: a value that would replace the
// object a nested name is in would drop the property that finds it.
func TestAnUnclearNestedMatchWritesNothing(t *testing.T) {
	for name, tc := range map[string]struct{ match, value, want string }{
		"another path in the value": {certificateName, `{"certificate": {"filePath": "/other"}}`, errConflict},
		"another variant":           {certificateName, `{"certificate": {"@type": "Text"}}`, errConflict},
		"a variant match leaves out": {
			`{"certificate.filePath": "/etc/tls/tls.crt"}`, `{"certificate": {"@type": "Text"}}`, errConflict,
		},
		"text in place of the object": {certificateName, `{"certificate": "text"}`, errConflict},
		"an empty part":               {`{"certificate.": "x"}`, `{}`, errMatch},
		"an empty first part":         {`{".filePath": "x"}`, `{}`, errMatch},
		"a name and a part of it":     {`{"certificate": "x", "certificate.filePath": "y"}`, `{}`, errMatch},
		"a part of the ID":            {`{"id.x": "a"}`, `{}`, errMatch},
		"a branch of an expression":   {`{"route.match.0.if": "true"}`, `{}`, errMatch},
		"a member of a set":           {`{"bind.x": "true"}`, `{}`, errMatch},
		"an alias by its number":      {`{"aliases.0.name": "sales"}`, `{}`, errMatch},
	} {
		srv, c := certificates(t)
		cr := certificate(tc.match, tc.value)
		if _, err := ext(c).Observe(context.Background(), cr); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: Observe error = %v, want %q", name, err, tc.want)
		}
		if _, err := ext(c).Update(context.Background(), cr); err == nil || slices.Contains(srv.Calls, certificateSet) {
			t.Errorf("%s: Update = %v, calls %v, want an error and no write", name, err, srv.Calls)
		}
	}
}
