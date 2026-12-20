// SPDX-FileCopyrightText: 2026 The devantler-tech Authors and The Crossplane Authors
//
// SPDX-License-Identifier: Apache-2.0

package reconciler

import (
	"context"
	"strings"
	"testing"

	"github.com/crossplane/crossplane-runtime/v2/pkg/logging"
	"github.com/crossplane/crossplane-runtime/v2/pkg/meta"
	"github.com/crossplane/crossplane-runtime/v2/pkg/reconciler/managed"
	"github.com/crossplane/crossplane-runtime/v2/pkg/resource"
	xpfake "github.com/crossplane/crossplane-runtime/v2/pkg/resource/fake"
	xpv2 "github.com/crossplane/crossplane/apis/v2/core/v2"
	"github.com/go-logr/logr"
	corev1 "k8s.io/api/core/v1"
	kerrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	"github.com/devantler-tech/provider-stalwart/apis/v1alpha1"
	"github.com/devantler-tech/provider-stalwart/internal/clients/stalwart"
	"github.com/devantler-tech/provider-stalwart/internal/clients/stalwart/stalwarttest"
)

const (
	mrNamespace = "mail"
	configName  = "default"
)

type managedExternal = managed.TypedExternalClient[*v1alpha1.Setting]

type tracker struct{ tracked int }

func (t *tracker) Track(context.Context, resource.ModernManaged) error {
	t.tracked++
	return nil
}

func keySecret(ns, key, value string) *corev1.Secret {
	return &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: "stalwart"},
		Data:       map[string][]byte{key: []byte(value)},
	}
}

func cpc(allowed ...string) *v1alpha1.ClusterProviderConfig {
	return &v1alpha1.ClusterProviderConfig{
		ObjectMeta: metav1.ObjectMeta{Name: configName},
		Spec: v1alpha1.ClusterProviderConfigSpec{
			AllowedNamespaces: allowed,
			Credentials: v1alpha1.ClusterProviderCredentials{
				Source:    xpv2.CredentialsSourceSecret,
				SecretRef: v1alpha1.CredentialsSecretRef{Namespace: "crossplane-system", Name: "stalwart", Key: "api-key"},
			},
		},
	}
}

func pc(ns string) *v1alpha1.ProviderConfig {
	return &v1alpha1.ProviderConfig{
		ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: configName},
		Spec: v1alpha1.ProviderConfigSpec{
			Credentials: v1alpha1.ProviderCredentials{
				Source:    xpv2.CredentialsSourceSecret,
				SecretRef: v1alpha1.LocalCredentialsSecretRef{Name: "stalwart", Key: "api-key"},
			},
		},
	}
}

func setting(ns, kind string) *v1alpha1.Setting {
	cr := &v1alpha1.Setting{ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: "example"}}
	if kind != "" {
		cr.SetProviderConfigReference(&xpv2.ProviderConfigReference{Kind: kind, Name: configName})
	}
	return cr
}

func newScheme(t *testing.T) *runtime.Scheme {
	t.Helper()
	scheme := runtime.NewScheme()
	if err := clientgoscheme.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	if err := v1alpha1.SchemeBuilder.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	return scheme
}

func newReconcilerFixture(t *testing.T, objects ...client.Object) (*stalwarttest.Server, client.Client) {
	t.Helper()
	srv := stalwarttest.New()
	t.Cleanup(srv.Close)
	kube := fake.NewClientBuilder().WithScheme(newScheme(t)).WithObjects(objects...).Build()
	return srv, kube
}

func TestNewClient(t *testing.T) {
	notSecret := cpc(mrNamespace)
	notSecret.Spec.Credentials.Source = xpv2.CredentialsSourceEnvironment
	// The fake client keeps an object that is being deleted only with a finalizer.
	now := metav1.Now()
	goneCPC, gonePC := cpc(mrNamespace), pc(mrNamespace)
	goneCPC.DeletionTimestamp, goneCPC.Finalizers = &now, []string{"in-use"}
	gonePC.DeletionTimestamp, gonePC.Finalizers = &now, []string{"in-use"}
	cases := map[string]struct {
		objs      []client.Object
		mg        *v1alpha1.Setting
		wantErr   string
		wantTrack int
	}{
		"ClusterProviderConfigAllowed": {
			objs:      []client.Object{keySecret("crossplane-system", "api-key", stalwarttest.Key+"\n"), cpc("other", mrNamespace)},
			mg:        setting(mrNamespace, v1alpha1.ClusterProviderConfigKind),
			wantTrack: 1,
		},
		"ProviderConfig": {
			objs:      []client.Object{keySecret(mrNamespace, "api-key", stalwarttest.Key), pc(mrNamespace)},
			mg:        setting(mrNamespace, v1alpha1.ProviderConfigKind),
			wantTrack: 1,
		},
		"ProviderConfigOfAnotherNamespace": {
			objs:    []client.Object{keySecret("other", "api-key", stalwarttest.Key), pc("other")},
			mg:      setting(mrNamespace, v1alpha1.ProviderConfigKind),
			wantErr: "cannot get ProviderConfig",
		},
		"ProviderConfigSecretOfAnotherNamespace": {
			// The Secret is looked up beside the ProviderConfig only.
			objs:      []client.Object{keySecret("crossplane-system", "api-key", stalwarttest.Key), pc(mrNamespace)},
			mg:        setting(mrNamespace, v1alpha1.ProviderConfigKind),
			wantErr:   "cannot get the API key Secret",
			wantTrack: 1,
		},
		"NamespaceNotAllowed": {
			objs:    []client.Object{keySecret("crossplane-system", "api-key", stalwarttest.Key), cpc("other")},
			mg:      setting(mrNamespace, v1alpha1.ClusterProviderConfigKind),
			wantErr: `namespace "mail" is not in spec.allowedNamespaces of ClusterProviderConfig "default"`,
		},
		"NoNamespaceAllowed": {
			objs:    []client.Object{keySecret("crossplane-system", "api-key", stalwarttest.Key), cpc()},
			mg:      setting(mrNamespace, v1alpha1.ClusterProviderConfigKind),
			wantErr: "is not in spec.allowedNamespaces",
		},
		"ClusterProviderConfigBeingDeleted": {
			objs:    []client.Object{keySecret("crossplane-system", "api-key", stalwarttest.Key), goneCPC},
			mg:      setting(mrNamespace, v1alpha1.ClusterProviderConfigKind),
			wantErr: "the provider config is being deleted",
		},
		"ProviderConfigBeingDeleted": {
			objs:    []client.Object{keySecret(mrNamespace, "api-key", stalwarttest.Key), gonePC},
			mg:      setting(mrNamespace, v1alpha1.ProviderConfigKind),
			wantErr: "the provider config is being deleted",
		},
		"NoProviderConfigRef": {
			mg:      setting(mrNamespace, ""),
			wantErr: "no providerConfigRef is set",
		},
		"OtherKind": {
			mg:      setting(mrNamespace, "SomethingElse"),
			wantErr: "providerConfigRef.kind must be ProviderConfig or ClusterProviderConfig",
		},
		"MissingClusterProviderConfig": {
			mg:      setting(mrNamespace, v1alpha1.ClusterProviderConfigKind),
			wantErr: "cannot get ClusterProviderConfig",
		},
		"NotSecret": {
			objs:    []client.Object{keySecret("crossplane-system", "api-key", stalwarttest.Key), notSecret},
			mg:      setting(mrNamespace, v1alpha1.ClusterProviderConfigKind),
			wantErr: "spec.credentials.source must be Secret",
		},
		"MissingSecret": {
			objs:      []client.Object{cpc(mrNamespace)},
			mg:        setting(mrNamespace, v1alpha1.ClusterProviderConfigKind),
			wantErr:   "cannot get the API key Secret",
			wantTrack: 1,
		},
		"MissingKey": {
			objs:      []client.Object{keySecret("crossplane-system", "other", stalwarttest.Key), cpc(mrNamespace)},
			mg:        setting(mrNamespace, v1alpha1.ClusterProviderConfigKind),
			wantErr:   `has no key "api-key"`,
			wantTrack: 1,
		},
		"EmptyToken": {
			objs:      []client.Object{keySecret("crossplane-system", "api-key", " \n"), cpc(mrNamespace)},
			mg:        setting(mrNamespace, v1alpha1.ClusterProviderConfigKind),
			wantErr:   "the API key is empty",
			wantTrack: 1,
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			srv, kube := newReconcilerFixture(t, tc.objs...)
			usage := &tracker{}
			c, err := NewClient(context.Background(), kube, kube, usage, stalwart.Settings{ServerURL: srv.URL, AllowHTTP: true}, tc.mg)
			if usage.tracked != tc.wantTrack {
				t.Errorf("usage tracked %d times, want %d", usage.tracked, tc.wantTrack)
			}
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("NewClient() error = %v, want one containing %q", err, tc.wantErr)
				}
				if strings.Contains(err.Error(), stalwarttest.Key) {
					t.Fatalf("NewClient() error %q repeats the key", err)
				}
				// A refused managed resource never reaches Stalwart.
				if n := len(srv.Calls); n != 0 {
					t.Fatalf("a refused managed resource sent %d requests to Stalwart", n)
				}
				return
			}
			if err != nil {
				t.Fatalf("NewClient() error = %v", err)
			}
			if _, err := c.GetSingleton(context.Background(), "Http"); err != nil {
				t.Fatalf("the client does not authenticate with the Secret's key: %v", err)
			}
		})
	}
}

// TestConnectRefusesBeforeAnyCall drives the connector the managed reconciler
// uses, so the refusal is proven where it matters.
func TestConnectRefusesBeforeAnyCall(t *testing.T) {
	srv := stalwarttest.New()
	defer srv.Close()
	kube := fake.NewClientBuilder().WithScheme(newScheme(t)).WithObjects(keySecret("crossplane-system", "api-key", stalwarttest.Key), cpc("trusted")).Build()
	usage := &tracker{}
	called := false
	conn := &Connector[*v1alpha1.Setting]{Kube: kube, Configs: kube, Usage: usage, Settings: stalwart.Settings{ServerURL: srv.URL, AllowHTTP: true}, External: func(*stalwart.Client) managedExternal {
		called = true
		return nil
	}}
	if _, err := conn.Connect(context.Background(), setting("untrusted", v1alpha1.ClusterProviderConfigKind)); err == nil {
		t.Fatal("Connect() accepted a managed resource from a namespace that is not allowed")
	}
	if called || usage.tracked != 0 || len(srv.Calls) != 0 {
		t.Fatalf("a refused Connect built a client (%v), tracked usage (%d) or called Stalwart (%d)", called, usage.tracked, len(srv.Calls))
	}
}

func TestCheckExternalName(t *testing.T) {
	const msg = "the external name is not %q"
	cases := map[string]struct {
		name    string
		wantErr string
	}{
		"Unset": {},
		"Same":  {name: "Http"},
		"Other": {name: "Authentication", wantErr: `the external name is not "Http"`},
	}
	for name, tc := range cases {
		mg := setting(mrNamespace, "")
		if tc.name != "" {
			meta.SetExternalName(mg, tc.name)
		}
		err := CheckExternalName(mg, "Http", msg)
		if (err == nil) != (tc.wantErr == "") || (err != nil && err.Error() != tc.wantErr) {
			t.Errorf("%s: CheckExternalName() = %v, want %q", name, err, tc.wantErr)
		}
	}
}

// TestDeleteWithoutCredentials runs the managed reconciler on a Setting
// that is being deleted after its ClusterProviderConfig and token Secret are
// gone: the finalizer must still come off, and Stalwart must not be called.
func TestDeleteWithoutCredentials(t *testing.T) {
	srv := stalwarttest.New()
	defer srv.Close()
	cr := setting(mrNamespace, v1alpha1.ClusterProviderConfigKind)
	cr.SetFinalizers([]string{managed.FinalizerName})
	cr.SetDeletionTimestamp(ptr.To(metav1.Now()))
	scheme := newScheme(t)
	kube := fake.NewClientBuilder().WithScheme(scheme).WithObjects(cr).WithStatusSubresource(cr).Build()
	usage := &tracker{}
	r := managed.NewReconciler(&xpfake.Manager{Client: kube, Scheme: scheme, Logger: logr.Discard()},
		resource.ManagedKind(v1alpha1.SettingGroupVersionKind),
		managed.WithTypedExternalConnector[*v1alpha1.Setting](&Connector[*v1alpha1.Setting]{
			Kube: kube, Configs: kube, Usage: usage, Settings: stalwart.Settings{ServerURL: srv.URL, AllowHTTP: true},
			External: func(*stalwart.Client) managedExternal {
				t.Fatal("Connect built a Stalwart client for a Setting that is being deleted")
				return nil
			},
		}),
		managed.WithLogger(logging.NewNopLogger()),
	)
	if _, err := r.Reconcile(context.Background(), reconcile.Request{NamespacedName: client.ObjectKeyFromObject(cr)}); err != nil {
		t.Fatalf("Reconcile() error = %v", err)
	}
	err := kube.Get(context.Background(), client.ObjectKeyFromObject(cr), &v1alpha1.Setting{})
	if !kerrors.IsNotFound(err) {
		t.Fatalf("the Setting kept its finalizer: Get() error = %v, want NotFound", err)
	}
	if usage.tracked != 0 || len(srv.Calls) != 0 {
		t.Fatalf("deleting tracked usage (%d) or called Stalwart (%d)", usage.tracked, len(srv.Calls))
	}
}

// TestConnectWhileDeletingWhenTheKindDeletes proves that a kind whose
// deletion changes Stalwart gets a real client while it is being deleted,
// and that the namespace check still comes first.
func TestConnectWhileDeletingWhenTheKindDeletes(t *testing.T) {
	cases := map[string]struct {
		allowed    string
		wantClient bool
	}{
		"Allowed":    {allowed: mrNamespace, wantClient: true},
		"NotAllowed": {allowed: "other"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			srv, kube := newReconcilerFixture(t, keySecret("crossplane-system", "api-key", stalwarttest.Key), cpc(tc.allowed))
			cr := setting(mrNamespace, v1alpha1.ClusterProviderConfigKind)
			cr.SetDeletionTimestamp(ptr.To(metav1.Now()))
			called := false
			conn := &Connector[*v1alpha1.Setting]{
				Kube: kube, Configs: kube, Usage: &tracker{}, Settings: stalwart.Settings{ServerURL: srv.URL, AllowHTTP: true}, Deletes: true,
				External: func(*stalwart.Client) managedExternal {
					called = true
					return nil
				},
			}
			_, err := conn.Connect(context.Background(), cr)
			if (err == nil) != tc.wantClient || called != tc.wantClient {
				t.Fatalf("Connect() of a deleting managed resource: err = %v, built a client %t; want a client %t", err, called, tc.wantClient)
			}
		})
	}
}

// TestTheConfigIsReadUncached: a cached copy of a config can predate its
// deletion or a narrowed allow-list, so the checks use the config the
// uncached reader returns, not the cached client's.
func TestTheConfigIsReadUncached(t *testing.T) {
	srv := stalwarttest.New()
	defer srv.Close()
	secret := keySecret("crossplane-system", "api-key", stalwarttest.Key)
	// The cache still allows the namespace; the API server no longer does.
	cached := fake.NewClientBuilder().WithScheme(newScheme(t)).WithObjects(secret, cpc(mrNamespace)).Build()
	current := fake.NewClientBuilder().WithScheme(newScheme(t)).WithObjects(cpc("other")).Build()
	usage := &tracker{}
	s := stalwart.Settings{ServerURL: srv.URL, AllowHTTP: true}
	_, err := NewClient(context.Background(), current, cached, usage, s, setting(mrNamespace, v1alpha1.ClusterProviderConfigKind))
	if err == nil || !strings.Contains(err.Error(), "is not in spec.allowedNamespaces") || usage.tracked != 0 {
		t.Errorf("NewClient() error = %v after %d usages; want the namespace refused before any", err, usage.tracked)
	}
}

// TestAConfigNameTooLongForALabelIsRefused: the usage tracker copies the name
// into a label, so a longer one is refused by name before anything is read.
func TestAConfigNameTooLongForALabelIsRefused(t *testing.T) {
	kube := fake.NewClientBuilder().WithScheme(newScheme(t)).Build()
	for n, want := range map[int]string{63: "cannot get", 64: "providerConfigRef.name must be at most 63 characters"} {
		cr := setting(mrNamespace, v1alpha1.ProviderConfigKind)
		cr.SetProviderConfigReference(&xpv2.ProviderConfigReference{Kind: v1alpha1.ProviderConfigKind, Name: strings.Repeat("a", n)})
		usage := &tracker{}
		_, err := NewClient(context.Background(), kube, kube, usage, stalwart.Settings{ServerURL: "https://mail.example"}, cr)
		if err == nil || !strings.Contains(err.Error(), want) || usage.tracked != 0 {
			t.Errorf("a name of %d: NewClient() error = %v after %d usages; want one containing %q before any", n, err, usage.tracked, want)
		}
	}
}
