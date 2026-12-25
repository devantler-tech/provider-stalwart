// SPDX-FileCopyrightText: 2026 The devantler-tech Authors and The Crossplane Authors
//
// SPDX-License-Identifier: Apache-2.0

// Package reconciler holds what every Stalwart managed resource controller
// shares: resolving the ProviderConfig or ClusterProviderConfig to a
// Stalwart client, the latter behind its namespace allow-list, checking the
// external name, comparing and late-initializing optional fields, and wiring
// a crossplane-runtime managed reconciler with safe-start support.
package reconciler

import (
	"context"
	"slices"

	"github.com/crossplane/crossplane-runtime/v2/pkg/controller"
	"github.com/crossplane/crossplane-runtime/v2/pkg/errors"
	"github.com/crossplane/crossplane-runtime/v2/pkg/event"
	"github.com/crossplane/crossplane-runtime/v2/pkg/feature"
	"github.com/crossplane/crossplane-runtime/v2/pkg/meta"
	"github.com/crossplane/crossplane-runtime/v2/pkg/ratelimiter"
	"github.com/crossplane/crossplane-runtime/v2/pkg/reconciler/managed"
	"github.com/crossplane/crossplane-runtime/v2/pkg/resource"
	"github.com/crossplane/crossplane-runtime/v2/pkg/statemetrics"
	xpv2 "github.com/crossplane/crossplane/apis/v2/core/v2"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	apisv1alpha1 "github.com/devantler-tech/provider-stalwart/apis/v1alpha1"
	"github.com/devantler-tech/provider-stalwart/internal/clients/stalwart"
)

const (
	errCopy             = "cannot copy the managed resource"
	errNoProviderConfig = "no providerConfigRef is set"
	errDeleting         = "the managed resource is being deleted"
	errKind             = "providerConfigRef.kind must be ProviderConfig or ClusterProviderConfig"
	errConfigDeleting   = "the provider config is being deleted: its API key is no longer used"
	errLongName         = "providerConfigRef.name must be at most 63 characters: the provider records it in a label"
	errGetPC            = "cannot get ProviderConfig"
	errGetCPC           = "cannot get ClusterProviderConfig"
	errNotAllowed       = "namespace %q is not in spec.allowedNamespaces of ClusterProviderConfig %q: managed resources here could change every setting its API key may change"
	errTrackPCUsage     = "cannot track provider config usage"
	errNotSecret        = "the provider config's spec.credentials.source must be Secret"
	errGetSecret        = "cannot get the API key Secret of the provider config"
	errNoKey            = "the API key Secret %s/%s has no key %q"
	errNewClient        = "cannot use the API key of the provider config"
)

// A Tracker records that a managed resource uses its provider config.
type Tracker interface {
	Track(ctx context.Context, mg resource.ModernManaged) error
}

// keyRef locates an API key: the value of a key of a Secret.
type keyRef struct {
	namespace, name, key string
}

// NewClient returns a Stalwart client with the API key of the provider
// config that mg references: a ProviderConfig of mg's namespace, whose Secret
// is in that namespace too, or a ClusterProviderConfig. Whoever can create
// these managed resources can change every setting the key may change, so it
// refuses, before reading the key and before recording any usage, a
// managed resource whose namespace the ClusterProviderConfig does not allow.
// It reads the config through configs, which must not be cached, so that these
// checks see the config as it is now.
func NewClient(ctx context.Context, configs client.Reader, kube client.Client, usage Tracker, s stalwart.Settings, mg resource.ModernManaged) (*stalwart.Client, error) {
	tr, err := keyRefOf(ctx, configs, mg)
	if err != nil {
		return nil, err
	}
	if err := usage.Track(ctx, mg); err != nil {
		return nil, errors.Wrap(err, errTrackPCUsage)
	}
	sec := &corev1.Secret{}
	if err := kube.Get(ctx, types.NamespacedName{Namespace: tr.namespace, Name: tr.name}, sec); err != nil {
		return nil, errors.Wrap(err, errGetSecret)
	}
	key, ok := sec.Data[tr.key]
	if !ok {
		return nil, errors.Errorf(errNoKey, tr.namespace, tr.name, tr.key)
	}
	c, err := stalwart.New(s, string(key))
	// The error never holds the key: New only says it is empty, or that
	// the settings are wrong.
	return c, errors.Wrap(err, errNewClient)
}

// maxConfigName is the longest value a Kubernetes label holds.
const maxConfigName = 63

// keyRefOf returns where the API key of the provider config that mg
// references is, once it has checked that mg may use that config. A config
// that is being deleted is refused: deleting one must stop the use of its key
// at once, also for a managed resource that starts to name it afterwards.
func keyRefOf(ctx context.Context, kube client.Reader, mg resource.ModernManaged) (keyRef, error) {
	ref := mg.GetProviderConfigReference()
	if ref == nil {
		return keyRef{}, errors.New(errNoProviderConfig)
	}
	// The usage tracker copies the name into a label, which holds at most
	// 63 characters, so a longer one could never be tracked.
	if len(ref.Name) > maxConfigName {
		return keyRef{}, errors.New(errLongName)
	}
	switch ref.Kind {
	case apisv1alpha1.ProviderConfigKind:
		return namespacedKeyRef(ctx, kube, mg, ref.Name)
	case apisv1alpha1.ClusterProviderConfigKind:
		return clusterKeyRef(ctx, kube, mg, ref.Name)
	default:
		return keyRef{}, errors.New(errKind)
	}
}

func namespacedKeyRef(ctx context.Context, kube client.Reader, mg resource.ModernManaged, name string) (keyRef, error) {
	pc := &apisv1alpha1.ProviderConfig{}
	if err := kube.Get(ctx, types.NamespacedName{Namespace: mg.GetNamespace(), Name: name}, pc); err != nil {
		return keyRef{}, errors.Wrap(err, errGetPC)
	}
	if !pc.GetDeletionTimestamp().IsZero() {
		return keyRef{}, errors.New(errConfigDeleting)
	}
	cd := pc.Spec.Credentials
	if cd.Source != xpv2.CredentialsSourceSecret {
		return keyRef{}, errors.New(errNotSecret)
	}
	// The Secret is always the ProviderConfig's neighbour: a
	// ProviderConfig cannot read a key from another namespace.
	return keyRef{namespace: pc.GetNamespace(), name: cd.SecretRef.Name, key: cd.SecretRef.Key}, nil
}

func clusterKeyRef(ctx context.Context, kube client.Reader, mg resource.ModernManaged, name string) (keyRef, error) {
	cpc := &apisv1alpha1.ClusterProviderConfig{}
	if err := kube.Get(ctx, types.NamespacedName{Name: name}, cpc); err != nil {
		return keyRef{}, errors.Wrap(err, errGetCPC)
	}
	if !cpc.GetDeletionTimestamp().IsZero() {
		return keyRef{}, errors.New(errConfigDeleting)
	}
	if !slices.Contains(cpc.Spec.AllowedNamespaces, mg.GetNamespace()) {
		return keyRef{}, errors.Errorf(errNotAllowed, mg.GetNamespace(), cpc.GetName())
	}
	cd := cpc.Spec.Credentials
	if cd.Source != xpv2.CredentialsSourceSecret {
		return keyRef{}, errors.New(errNotSecret)
	}
	return keyRef{namespace: cd.SecretRef.Namespace, name: cd.SecretRef.Name, key: cd.SecretRef.Key}, nil
}

// A Connector produces the external client of one managed resource kind.
type Connector[T resource.ModernManaged] struct {
	Kube client.Client
	// Configs reads the provider configs. It must not be a cached reader:
	// a cached copy could predate a deletion or a narrowed allow-list, and
	// both are checked before the key is read.
	Configs  client.Reader
	Usage    Tracker
	Settings stalwart.Settings
	// External builds the kind's external client from a Stalwart client.
	External func(c *stalwart.Client) managed.TypedExternalClient[T]
	// Deletes is whether deleting a managed resource of the kind deletes
	// something in Stalwart. The managed reconciler connects to a
	// managed resource that is being deleted only when its management
	// policies include Delete.
	Deletes bool
}

// Connect resolves the managed resource's provider config to a Stalwart
// client. A managed resource of a kind whose deletion changes nothing in
// Stalwart gets, while it is being deleted, a client that reads no
// credentials and never calls Stalwart, so that its deletion finishes even
// when its provider config, the Secret or the key is already gone.
func (c *Connector[T]) Connect(ctx context.Context, mg T) (managed.TypedExternalClient[T], error) {
	if meta.WasDeleted(mg) && !c.Deletes {
		return deleting[T]{}, nil
	}
	cc, err := NewClient(ctx, c.Configs, c.Kube, c.Usage, c.Settings, mg)
	if err != nil {
		return nil, err
	}
	return c.External(cc), nil
}

// A Kind describes one managed resource kind to reconcile.
type Kind struct {
	GroupKind string
	GVK       schema.GroupVersionKind
	Object    client.Object
	List      resource.ManagedList
	// Options are added to the managed reconciler's defaults; they must
	// include the kind's external connector.
	Options []managed.ReconcilerOption
}

// SetupGated adds a controller for the kind once its CRD is established.
func SetupGated(mgr ctrl.Manager, o controller.Options, k Kind) error {
	o.Gate.Register(func() {
		if err := Setup(mgr, o, k); err != nil {
			panic(errors.Wrapf(err, "cannot setup %s controller", k.GroupKind))
		}
	}, k.GVK)
	return nil
}

// Setup adds a controller that reconciles the kind's managed resources.
func Setup(mgr ctrl.Manager, o controller.Options, k Kind) error {
	if o.MetricOptions != nil && o.MetricOptions.MRStateMetrics != nil {
		stateMetricsRecorder := statemetrics.NewMRStateRecorder(
			mgr.GetClient(), o.Logger, o.MetricOptions.MRStateMetrics, k.List, o.MetricOptions.PollStateMetricInterval,
		)
		if err := mgr.Add(stateMetricsRecorder); err != nil {
			return errors.Wrapf(err, "cannot register MR state metrics recorder for %s", k.GroupKind)
		}
	}

	name := managed.ControllerName(k.GroupKind)
	return ctrl.NewControllerManagedBy(mgr).
		Named(name).
		WithOptions(o.ForControllerRuntime()).
		WithEventFilter(resource.DesiredStateChanged()).
		For(k.Object).
		Complete(ratelimiter.NewReconciler(name, newReconciler(mgr, o, k), o.GlobalRateLimiter))
}

// newReconciler returns the managed reconciler that Setup uses for the kind.
func newReconciler(mgr ctrl.Manager, o controller.Options, k Kind) *managed.Reconciler {
	name := managed.ControllerName(k.GroupKind)

	opts := []managed.ReconcilerOption{
		managed.WithLogger(o.Logger.WithValues("controller", name)),
		managed.WithPollInterval(o.PollInterval),
		// The external name is a name the spec holds, such as a
		// Setting's object type, which Create sets from the spec; never
		// the resource name, so the default name-as-external-name
		// initializer is replaced with none.
		managed.WithInitializers(),
		managed.WithFinalizer(newFinalizer(mgr.GetClient())),
		// A create whose answer was lost is safe to retry: Observe finds
		// the object by the type in the spec, so a retry sees what the
		// lost create set instead of setting it again blind.
		managed.WithDeterministicExternalName(true),
		managed.WithRecorder(event.NewAPIRecorder(mgr.GetEventRecorderFor(name))), //nolint:staticcheck // Crossplane still uses the old events API, see https://github.com/crossplane/crossplane/issues/7152
	}
	opts = append(opts, k.Options...)

	if o.Features.Enabled(feature.EnableBetaManagementPolicies) {
		opts = append(opts, managed.WithManagementPolicies())
	}
	if o.MetricOptions != nil {
		opts = append(opts, managed.WithMetricRecorder(o.MetricOptions.MRMetrics))
	}

	return managed.NewReconciler(mgr, resource.ManagedKind(k.GVK), opts...)
}

// newFinalizer returns the finalizer of managed resources. Unlike the default
// one, it keeps the status that Observe set.
func newFinalizer(kube client.Client) resource.Finalizer {
	return finalizer{resource.NewAPIFinalizer(kube, managed.FinalizerName)}
}

// finalizer adds the finalizer to a copy of the managed resource. The API
// server's answer to an update holds the stored status, which would replace the
// one that Observe just set and that is not stored yet. An existing resource could
// then show no Ready condition until the next poll.
type finalizer struct{ resource.Finalizer }

func (f finalizer) AddFinalizer(ctx context.Context, obj resource.Object) error {
	updated, ok := obj.DeepCopyObject().(resource.Object)
	if !ok {
		return errors.New(errCopy)
	}
	if err := f.Finalizer.AddFinalizer(ctx, updated); err != nil {
		return err
	}
	obj.SetFinalizers(updated.GetFinalizers())
	obj.SetResourceVersion(updated.GetResourceVersion())
	return nil
}

// NewUsageTracker returns the ProviderConfigUsage tracker of this provider.
func NewUsageTracker(kube client.Client) *resource.ProviderConfigUsageTracker {
	return resource.NewProviderConfigUsageTracker(kube, &apisv1alpha1.ProviderConfigUsage{})
}

// deleting is the external client of a managed resource that is being
// deleted. It reports the external resource gone, so the managed reconciler
// removes the finalizer at once, and it never calls Stalwart.
type deleting[T resource.ModernManaged] struct{}

func (deleting[T]) Observe(context.Context, T) (managed.ExternalObservation, error) {
	return managed.ExternalObservation{}, nil
}

func (deleting[T]) Create(context.Context, T) (managed.ExternalCreation, error) {
	return managed.ExternalCreation{}, errors.New(errDeleting)
}

func (deleting[T]) Update(context.Context, T) (managed.ExternalUpdate, error) {
	return managed.ExternalUpdate{}, errors.New(errDeleting)
}

func (deleting[T]) Delete(context.Context, T) (managed.ExternalDelete, error) {
	return managed.ExternalDelete{}, nil
}

func (deleting[T]) Disconnect(context.Context) error { return nil }
