// SPDX-FileCopyrightText: 2026 The devantler-tech Authors and The Crossplane Authors
//
// SPDX-License-Identifier: Apache-2.0

// Package setting reconciles Setting managed resources with the singleton
// management objects of a Stalwart server.
package setting

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"maps"
	"math/big"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/crossplane/crossplane-runtime/v2/pkg/controller"
	"github.com/crossplane/crossplane-runtime/v2/pkg/errors"
	"github.com/crossplane/crossplane-runtime/v2/pkg/meta"
	"github.com/crossplane/crossplane-runtime/v2/pkg/reconciler/managed"
	xpv2 "github.com/crossplane/crossplane/apis/v2/core/v2"
	corev1 "k8s.io/api/core/v1"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/devantler-tech/provider-stalwart/apis/v1alpha1"
	"github.com/devantler-tech/provider-stalwart/internal/clients/stalwart"
	"github.com/devantler-tech/provider-stalwart/internal/controller/reconciler"
)

const (
	errExternalName = "the crossplane.io/external-name annotation is not this Setting's spec.forProvider.object %q"
	errUnnamed      = "nothing is written: spec.managementPolicies allows Update but not Create, so set the crossplane.io/external-name annotation to %q"
	errGet          = "cannot get the %s settings"
	errLive         = "the server sent a %s setting that is not JSON"
	errUpdate       = "cannot update the %s settings"
	errReload       = "the %s settings are stored, but the server's settings cannot be reloaded"
	errSave         = "cannot save the pending reload of the %s settings, so nothing was written"
	errWait         = "gave up waiting for another Setting's write; the %s settings are unchanged"
	errWaitRead     = "gave up waiting for another Setting's check; the %s settings were not read"
	diffPending     = "a reload of the server's settings is pending"
	errPath         = "spec.forProvider.value: a property name must not contain /: set a nested key inside its property's object"
	errValue        = "spec.forProvider.value must be a JSON object of properties, without id"
	errMatch        = "match must name at least one property, without id, a name with / or an empty part between dots, must not name both a property and a part of it, and must not look inside an expression's branches, a set or an account's aliases"
	errMany         = "more than one %s has the properties of match, so nothing was compared or written"
	errReference    = "cannot resolve the reference for property %q"
	errTwice        = "property %q is in more than one of spec.forProvider.value, references and secretRefs, or twice in one of them"
	errSecret       = "cannot read the Secret for property %q"
	errSecretKey    = "the Secret for property %q has no text under the key its secretRef names"
	errSecretJSON   = "the Secret for property %q does not hold one JSON object or array"
	errMissing      = "no %s has the properties of match"
	errPlaceholder  = "property %q does not contain the placeholder of its reference"
	errObjectID     = "the ID the server gave the %s cannot be put inside a text"
	errFull         = "no %s has the properties of match, and the server has %d or more, so the provider creates no more"
	errConflict     = "spec.forProvider.value changes a property that spec.forProvider.match names: the object would no longer match"
)

// errNoUpdate refuses to change a keyed object without permission.
var errNoUpdate = errors.New("the object that spec.forProvider.match names exists and differs, and spec.managementPolicies does not allow Update, so nothing was written or reloaded")

// maxManaged is how many objects a type may hold before the provider creates
// no more. It is well below stalwart.MaxObjects, past which no Setting of the
// type can be checked, so that creates still running when their requests
// failed do not reach that.
const maxManaged = stalwart.MaxObjects / 2

// variantKey names the variant of an object value: values of different
// variants are never merged.
const variantKey = "@type"

// SetupGated adds a controller that reconciles Settings once their CRD
// exists.
func SetupGated(mgr ctrl.Manager, o controller.Options, s stalwart.Settings) error {
	return reconciler.SetupGated(mgr, o, reconciler.Kind{
		GroupKind: v1alpha1.SettingGroupKind,
		GVK:       v1alpha1.SettingGroupVersionKind,
		Object:    &v1alpha1.Setting{},
		List:      &v1alpha1.SettingList{},
		Options: []managed.ReconcilerOption{
			managed.WithTypedExternalConnector[*v1alpha1.Setting](&reconciler.Connector[*v1alpha1.Setting]{
				Kube:     mgr.GetClient(),
				Configs:  mgr.GetAPIReader(),
				Usage:    reconciler.NewUsageTracker(mgr.GetClient()),
				Settings: s,
				External: func(c *stalwart.Client) managed.TypedExternalClient[*v1alpha1.Setting] {
					return NewExternal(c, mgr.GetClient(), func(ctx context.Context, cr *v1alpha1.Setting) error {
						return mgr.GetClient().Status().Update(ctx, cr)
					})
				},
			}),
		},
	})
}

// SaveStatus writes a Setting's status to the Kubernetes API.
type SaveStatus func(ctx context.Context, cr *v1alpha1.Setting) error

// NewExternal returns the external client of Settings. It reads the Secrets of
// secretRefs through secrets, and saves the status through save before every
// write to the server.
func NewExternal(c *stalwart.Client, secrets client.Reader, save SaveStatus) managed.TypedExternalClient[*v1alpha1.Setting] {
	return &external{client: c, secrets: secrets, save: save}
}

// external is connected once per reconcile.
type external struct {
	client  *stalwart.Client
	secrets client.Reader
	// save writes the status before a write to the server, so that the
	// pending reload mark survives a crash during the write.
	save SaveStatus
}

// Observe reads the object and compares the properties the spec manages.
// Every server always has every singleton, so the object is reported
// missing only until Create has recorded the object type as the external
// name, and while the Setting is being deleted: Delete changes nothing on
// the server, so there is nothing to wait for. A keyed object is also missing
// when nothing matches.
func (e *external) Observe(ctx context.Context, cr *v1alpha1.Setting) (managed.ExternalObservation, error) {
	if meta.WasDeleted(cr) {
		return managed.ExternalObservation{}, nil
	}
	p := cr.Spec.ForProvider
	if err := reconciler.CheckExternalName(cr, p.Object, errExternalName); err != nil {
		return managed.ExternalObservation{}, err
	}
	// While a reload is owed and the policies let set send it, Observe reads
	// nothing: the reconcile has one deadline, and a slow read here would
	// leave set, which reads, writes what differs and reloads, no time for
	// the reload. The status keeps the differences last observed.
	pending := cr.Status.AtProvider.ReloadPending
	if pending && mayWrite(cr) {
		return owing(cr), nil
	}
	want, live, err := e.check(ctx, cr)
	if err != nil {
		return managed.ExternalObservation{}, err
	}
	if live == nil {
		cr.SetConditions(xpv2.Unavailable().WithMessage("No object matches spec.forProvider.match."))
		cr.Status.AtProvider = v1alpha1.SettingObservation{ReloadPending: pending}
		return managed.ExternalObservation{}, unenforced(cr, errMissing)
	}
	differs := differing(want, live.properties)
	cr.Status.AtProvider = v1alpha1.SettingObservation{Differs: differs, ReloadPending: pending}
	if meta.GetExternalName(cr) == "" {
		return managed.ExternalObservation{}, unenforced(cr, errUnnamed)
	}
	cr.SetConditions(xpv2.Available())
	return managed.ExternalObservation{
		ResourceExists:   true,
		ResourceUpToDate: len(differs) == 0 && !pending,
		Diff:             diff(differs, pending),
	}, held(cr, differs)
}

// unenforced returns the error msg for a Setting that Observe reports missing
// when only Update may write it. The reconciler never calls Update for a
// missing object: it would mark the Setting Synced though nothing enforces it.
func unenforced(cr *v1alpha1.Setting, msg string) error {
	if allowed(cr, xpv2.ManagementActionUpdate) && !allowed(cr, xpv2.ManagementActionCreate) {
		return errors.Errorf(msg, cr.Spec.ForProvider.Object)
	}
	return nil
}

// held is the error for a keyed object that differs under policies that let
// the Setting create it but not correct it: nothing else would report that.
func held(cr *v1alpha1.Setting, differs []string) error {
	if cr.Spec.ForProvider.Match == nil || len(differs) == 0 ||
		allowed(cr, xpv2.ManagementActionUpdate) || !allowed(cr, xpv2.ManagementActionCreate) {
		return nil
	}
	return errNoUpdate
}

// owing is what Observe reports so that the reconciler calls the method that
// sends the reload cr owes. It calls Create only for a missing resource.
func owing(cr *v1alpha1.Setting) managed.ExternalObservation {
	if meta.GetExternalName(cr) == "" || !allowed(cr, xpv2.ManagementActionUpdate) {
		return managed.ExternalObservation{}
	}
	cr.SetConditions(xpv2.Available())
	return managed.ExternalObservation{ResourceExists: true, Diff: diffPending}
}

// check is read, one Setting at a time. A caller whose context ends while it
// waits returns at once: nothing was sent, and the next poll checks again.
func (e *external) check(ctx context.Context, cr *v1alpha1.Setting) (want map[string]any, live *found, err error) {
	select {
	case reads <- struct{}{}:
	case <-ctx.Done():
		return nil, nil, errors.Wrapf(ctx.Err(), errWaitRead, cr.Spec.ForProvider.Object)
	}
	defer func() { <-reads }()
	return e.read(ctx, cr)
}

// diff describes what keeps a Setting from being up to date: the names of the
// properties that differ, never their values, which can be private, and a
// pending reload.
func diff(differs []string, pending bool) string {
	var out []string
	if len(differs) > 0 {
		out = append(out, "properties "+strings.Join(differs, ", "))
	}
	if pending {
		out = append(out, diffPending)
	}
	return strings.Join(out, "; ")
}

// found is the live object a Setting manages.
type found struct {
	id         string
	properties map[string]any
}

// read returns the desired properties and the live object, which is nil when
// no object matches the spec's match. A singleton always exists.
func (e *external) read(ctx context.Context, cr *v1alpha1.Setting) (want map[string]any, live *found, err error) {
	p := cr.Spec.ForProvider
	if want, err = desired(p.Value); err != nil {
		return nil, nil, err
	}
	// Secrets come first: a reference may put an ID inside what they fill.
	if err := e.fromSecrets(ctx, cr.GetNamespace(), p.SecretRefs, want); err != nil {
		return nil, nil, err
	}
	if err := e.resolve(ctx, p.References, want); err != nil {
		return nil, nil, err
	}
	if p.Match != nil {
		live, err = e.matched(ctx, cr, want)
		return want, live, err
	}
	raw, err := e.client.GetSingleton(ctx, p.Object)
	if err != nil {
		return nil, nil, errors.Wrapf(err, errGet, p.Object)
	}
	properties, err := decoded(raw, p.Object)
	if err != nil {
		return nil, nil, err
	}
	return want, &found{id: stalwart.SingletonID, properties: properties}, nil
}

// objectID is what JMAP allows as an ID. None of these characters can end or
// change the text around it.
var objectID = regexp.MustCompile(`^[A-Za-z0-9_-]{1,255}$`)

// resolve adds to want each property a reference fills, with the ID of the
// object the reference picks, or puts that ID in place of the reference's
// placeholder. No such object is an error: the server gives the ID, so there
// is nothing to compare or write without it.
func (e *external) resolve(ctx context.Context, references []v1alpha1.Reference, want map[string]any) error {
	for _, r := range references {
		_, inValue := want[r.Property]
		if inValue && r.Placeholder == "" {
			return errors.Errorf(errTwice, r.Property)
		}
		match, err := matching(r.Match)
		if err != nil {
			return errors.Wrapf(err, errReference, r.Property)
		}
		target, _, err := e.find(ctx, r.Object, match)
		if err != nil {
			return errors.Wrapf(err, errReference, r.Property)
		}
		if target == nil {
			return errors.Wrapf(errors.Errorf(errMissing, r.Object), errReference, r.Property)
		}
		if want[r.Property], err = filled(want[r.Property], r, target.id); err != nil {
			return err
		}
	}
	return nil
}

// fromSecrets adds to want each property a secretRef fills, with the text from
// that key of the Secret, or with the object or array it holds as JSON. The
// Secret is always in the Setting's own namespace. Each
// Secret is read once, so that properties from one Secret always come from the
// same version of it. The errors never hold the text.
func (e *external) fromSecrets(ctx context.Context, namespace string, refs []v1alpha1.SecretRef, want map[string]any) error {
	read := make(map[string]*corev1.Secret, len(refs))
	for _, r := range refs {
		if _, taken := want[r.Property]; taken {
			return errors.Errorf(errTwice, r.Property)
		}
		secret := read[r.Name]
		if secret == nil {
			secret = &corev1.Secret{}
			if err := e.secrets.Get(ctx, types.NamespacedName{Namespace: namespace, Name: r.Name}, secret); err != nil {
				return errors.Wrapf(err, errSecret, r.Property)
			}
			read[r.Name] = secret
		}
		text := secret.Data[r.Key]
		if len(text) == 0 || !utf8.Valid(text) {
			return errors.Errorf(errSecretKey, r.Property)
		}
		if r.Format != v1alpha1.SecretFormatJSON {
			want[r.Property] = string(text)
			continue
		}
		value, ok := structured(text)
		if !ok {
			return errors.Errorf(errSecretJSON, r.Property)
		}
		want[r.Property] = value
	}
	return nil
}

// structured returns the JSON object or array that text holds. It gives no
// reason when there is none, because a decoding error quotes the text.
func structured(text []byte) (any, bool) {
	var value any
	if decode(text, &value) != nil {
		return nil, false
	}
	switch value.(type) {
	case map[string]any, []any:
		return value, true
	}
	return nil, false
}

// filled returns the value of the property a reference fills: the ID, or value
// with the ID in place of the placeholder.
func filled(value any, r v1alpha1.Reference, id string) (any, error) {
	if r.Placeholder == "" {
		return id, nil
	}
	if !objectID.MatchString(id) {
		return nil, errors.Errorf(errObjectID, r.Object)
	}
	value, count := substituted(value, r.Placeholder, id)
	if count == 0 && !empty(value) {
		return nil, errors.Errorf(errPlaceholder, r.Property)
	}
	return value, nil
}

// empty reports whether value is an object or array with nothing in it, such as
// the aliases of an account that has none. It has no place for an ID.
func empty(value any) bool {
	switch v := value.(type) {
	case map[string]any:
		return len(v) == 0
	case []any:
		return len(v) == 0
	}
	return false
}

// substituted returns value with id in place of placeholder in each of its
// texts, and how many times it stood there. The keys of an object stay.
func substituted(value any, placeholder, id string) (any, int) {
	switch v := value.(type) {
	case string:
		return strings.ReplaceAll(v, placeholder, id), strings.Count(v, placeholder)
	case map[string]any:
		out, total := make(map[string]any, len(v)), 0
		for k, inner := range v {
			x, count := substituted(inner, placeholder, id)
			out[k], total = x, total+count
		}
		return out, total
	case []any:
		out, total := make([]any, len(v)), 0
		for i, inner := range v {
			x, count := substituted(inner, placeholder, id)
			out[i], total = x, total+count
		}
		return out, total
	}
	return value, 0
}

// matched returns the object the spec's match picks, or nil if there is none.
//
// A value that changes what match names is refused before the object is read:
// it would stop matching, and the next reconcile would create another.
func (e *external) matched(ctx context.Context, cr *v1alpha1.Setting, want map[string]any) (*found, error) {
	p := cr.Spec.ForProvider
	match, err := matching(p.Match)
	if err != nil {
		return nil, err
	}
	if len(differing(match, whenCreated(match, want))) != 0 {
		return nil, errors.New(errConflict)
	}
	live, count, err := e.find(ctx, p.Object, match)
	if err == nil && live == nil && count >= maxManaged && allowed(cr, xpv2.ManagementActionCreate) {
		return nil, errors.Errorf(errFull, p.Object, maxManaged)
	}
	return live, err
}

// find returns the one object of type object that has the properties of match,
// or nil if there is none, and how many objects of the type there are. Two
// matches are an error: the provider cannot tell which one the spec means. It
// looks on every read, so the ID the server gave the object is never stored
// and a rebuilt server needs no change to the spec.
func (e *external) find(ctx context.Context, object string, match map[string]any) (live *found, count int, err error) {
	objects, err := e.client.ListObjects(ctx, object)
	if err != nil {
		return nil, 0, errors.Wrapf(err, errGet, object)
	}
	for id, raw := range objects {
		properties, err := decoded(raw, object)
		if err != nil {
			return nil, 0, err
		}
		if len(differing(match, properties)) != 0 {
			continue
		}
		if live != nil {
			return nil, 0, errors.Errorf(errMany, object)
		}
		live = &found{id: id, properties: properties}
	}
	return live, len(objects), nil
}

// decoded decodes the properties of an object of the server.
func decoded(raw map[string]json.RawMessage, object string) (map[string]any, error) {
	properties := make(map[string]any, len(raw))
	for k, v := range raw {
		var x any
		if decode(v, &x) != nil {
			return nil, errors.Errorf(errLive, object)
		}
		properties[k] = x
	}
	return properties, nil
}

// Create sets the properties that differ, if any, or creates the object when
// none matches, and records the object type as the external name. Adopting an
// object that already has every value writes nothing.
func (e *external) Create(ctx context.Context, cr *v1alpha1.Setting) (managed.ExternalCreation, error) {
	cr.SetConditions(xpv2.Creating())
	if err := e.set(ctx, cr); err != nil {
		return managed.ExternalCreation{}, err
	}
	meta.SetExternalName(cr, cr.Spec.ForProvider.Object)
	return managed.ExternalCreation{}, nil
}

// Update sets the properties that differ. It also makes a keyed object that is
// gone, if the management policies allow Create: while a reload is owed,
// Observe reports the object without looking for it.
func (e *external) Update(ctx context.Context, cr *v1alpha1.Setting) (managed.ExternalUpdate, error) {
	return managed.ExternalUpdate{}, e.set(ctx, cr)
}

// Delete changes nothing. A singleton cannot be deleted, and removing a keyed
// object can lose data, a domain or a listener in use, so the server keeps it
// with the values it has.
func (e *external) Delete(context.Context, *v1alpha1.Setting) (managed.ExternalDelete, error) {
	return managed.ExternalDelete{}, nil
}

func (e *external) Disconnect(context.Context) error { return nil }

// reads lets one Setting at a time be checked for drift. The provider checks
// many resources at once, all on one server and often with one API key, and
// a server refuses an account's requests above a small number in flight. A
// write does not wait here: it has its own queue and its deadlines count on
// its requests leaving at once, so at most one check and one write are in
// flight together.
var reads = make(chan struct{}, 1)

// writes serializes every write and reload of every Setting. Two Settings that
// manage different keys of one property cannot write back a value the other
// has just changed, unless they disagree on its @type, which replaces the
// value whole, and reloads never overlap: Stalwart builds a reload from
// the settings it reads when the reload starts, so a slow reload could
// otherwise install an older snapshot after a newer one. A reload the provider
// abandons, after its timeout or when its pod stops, may still run on the
// server; docs/settings.md says to reload by hand after either.
//
// It is a one-slot channel rather than a mutex, so a reconcile whose context
// ends while another Setting writes gives up instead of waiting past its
// deadline.
var writes = make(chan struct{}, 1)

// set sends the properties that differ, then reloads the server's settings,
// which the server needs before it serves them. It reads the object again
// first, so that the write keeps what changed on the server since Observe.
// A write marks a reload pending and saves the mark to the status before it
// is sent, and only a successful reload clears the mark: a write the server
// stored but never reloaded, even because the provider crashed, is reloaded
// later.
//
// A reload an earlier write still owes is folded into the reload after the
// new write, so a change the spec has since withdrawn, by writing the old
// value, is never activated on its own. Removing the property writes nothing,
// so the owed reload then activates the stored change. It is sent anyway
// when a singleton without references cannot be read or compared, or when the server answers the
// new write with an error: a refusal of the object (a SetError) stored
// nothing, so it leaves only the earlier reload owed; after any other answer
// the server may have stored the write, so the mark stays (failedUpdate).
//
// The managed reconciler puts the stored status back after Create, so set
// saves a mark it cleared itself; otherwise the next reconcile would reload
// again. Should that save fail, the cost is that one extra reload.
func (e *external) set(ctx context.Context, cr *v1alpha1.Setting) error {
	select {
	case writes <- struct{}{}:
	case <-ctx.Done():
		return errors.Wrapf(ctx.Err(), errWait, cr.Spec.ForProvider.Object)
	}
	defer func() { <-writes }()
	return e.write(ctx, cr)
}

// change is one write to the server.
type change func(ctx context.Context) error

// whenCreated returns the properties of an object made from match and want. It
// puts want onto match as an update puts it onto a live object, so that a
// value which would drop a nested property match names shows as a conflict.
func whenCreated(match, want map[string]any) map[string]any {
	properties := maps.Clone(match)
	for k, v := range want {
		properties[k] = merge(k, v, match[k])
	}
	return properties
}

// changes returns the write that makes live match want, or nil if it does. A
// missing object is created only if the management policies allow Create.
//
// A keyed object that exists and differs is not changed when the management
// policies leave out Update, though Create may have been called for it: it
// appeared after Observe looked, the Setting is new, or a reload is owed.
func (e *external) changes(cr *v1alpha1.Setting, want map[string]any, live *found) (change, error) {
	p := cr.Spec.ForProvider
	if live == nil {
		if !allowed(cr, xpv2.ManagementActionCreate) {
			return nil, errors.Errorf(errMissing, p.Object)
		}
		match, err := matching(p.Match)
		if err != nil {
			return nil, err
		}
		properties := whenCreated(match, want)
		return func(ctx context.Context) error { return e.client.CreateObject(ctx, p.Object, properties) }, nil
	}
	differs := differing(want, live.properties)
	if len(differs) == 0 {
		return nil, nil
	}
	if p.Match != nil && !allowed(cr, xpv2.ManagementActionUpdate) {
		return nil, errNoUpdate
	}
	update := make(map[string]any, len(differs))
	for _, k := range differs {
		update[k] = merge(k, want[k], live.properties[k])
	}
	return func(ctx context.Context) error { return e.client.UpdateObject(ctx, p.Object, live.id, update) }, nil
}

// plan reads the object again and returns the write it needs, or nil.
func (e *external) plan(ctx context.Context, cr *v1alpha1.Setting) (change, error) {
	want, live, err := e.readLeavingTime(ctx, cr)
	if err != nil {
		return nil, err
	}
	return e.changes(cr, want, live)
}

// looksUp reports whether the spec finds an object by its properties, or takes
// a text from a Secret. While that fails, it is not known that the stored
// object is the one the spec describes, so a reload could activate values the
// spec no longer has: an owed reload waits until everything is found and right.
func looksUp(p v1alpha1.SettingParameters) bool {
	return p.Match != nil || len(p.References) != 0 || len(p.SecretRefs) != 0
}

// write is set's work, done while it holds the writes lock.
func (e *external) write(ctx context.Context, cr *v1alpha1.Setting) error {
	p := cr.Spec.ForProvider
	stored := cr.Status.AtProvider.ReloadPending
	defer func() {
		if stored && !cr.Status.AtProvider.ReloadPending {
			_ = e.save(ctx, cr)
		}
	}()
	send, err := e.plan(ctx, cr)
	if err != nil && looksUp(p) {
		return err
	}
	if err != nil {
		return errors.Join(err, e.reload(ctx, cr))
	}
	if send != nil {
		owed := cr.Status.AtProvider.ReloadPending
		cr.Status.AtProvider.ReloadPending = true
		if err := e.save(ctx, cr); err != nil {
			// Nothing new is written. A reload an earlier write owes waits
			// too: the stored value is known to differ from the spec, and
			// a reload would activate it, even a value the spec withdrew.
			cr.Status.AtProvider.ReloadPending = owed
			return errors.Wrapf(err, errSave, p.Object)
		}
		stored = true
		if err := send(ctx); err != nil {
			return e.failedUpdate(ctx, cr, err, owed)
		}
	}
	if err := e.reload(ctx, cr); err != nil {
		return err
	}
	cr.Status.AtProvider = v1alpha1.SettingObservation{}
	return nil
}

// reloadReserve is the part of a reconcile's deadline that write keeps for a
// reload cr already owes: its read gives up that much earlier, so that a read
// the server does not answer leaves time to send the reload.
var reloadReserve = 15 * time.Second

// leavingTime returns ctx, cut short by reloadReserve while a reload is owed.
func leavingTime(ctx context.Context, owed bool) (context.Context, context.CancelFunc) {
	if d, ok := ctx.Deadline(); ok && owed {
		return context.WithDeadline(ctx, d.Add(-reloadReserve))
	}
	return ctx, func() {}
}

// readLeavingTime is read, cut short while a reload is owed.
func (e *external) readLeavingTime(ctx context.Context, cr *v1alpha1.Setting) (want map[string]any, live *found, err error) {
	ctx, cancel := leavingTime(ctx, cr.Status.AtProvider.ReloadPending)
	defer cancel()
	return e.read(ctx, cr)
}

// mayWrite reports whether the managed reconciler will call a method that
// sends a reload cr owes. For a Setting with an external name that is Update:
// the reconciler calls Create only for a missing resource. For one without,
// it is Create alone: the reconciler never calls Update for a missing
// resource. Create also counts for a keyed object, which it may have made:
// Observe then reports it missing, so that Create finishes the reload.
func mayWrite(cr *v1alpha1.Setting) bool {
	if meta.GetExternalName(cr) != "" && allowed(cr, xpv2.ManagementActionUpdate) {
		return true
	}
	creates := meta.GetExternalName(cr) == "" || cr.Spec.ForProvider.Match != nil
	return creates && allowed(cr, xpv2.ManagementActionCreate)
}

// allowed reports whether cr's management policies allow action. No policies
// is the default: all of them.
func allowed(cr *v1alpha1.Setting, action xpv2.ManagementAction) bool {
	p := cr.GetManagementPolicies()
	return len(p) == 0 || slices.Contains(p, xpv2.ManagementActionAll) || slices.Contains(p, action)
}

// reload sends the reload the mark says is owed, if any, and clears the mark.
func (e *external) reload(ctx context.Context, cr *v1alpha1.Setting) error {
	if !cr.Status.AtProvider.ReloadPending {
		return nil
	}
	if err := e.client.ReloadSettings(ctx); err != nil {
		return errors.Wrapf(err, errReload, cr.Spec.ForProvider.Object)
	}
	cr.Status.AtProvider.ReloadPending = false
	return nil
}

// failedUpdate handles an update that returned err. After a refusal only the
// reload an earlier write owed stays owed; after any other answer the server
// may have stored the update, so the mark stays. Either way the reload still
// owed is sent at once. When the request failed on the way, nothing is sent
// and the mark stays for the next reconcile.
func (e *external) failedUpdate(ctx context.Context, cr *v1alpha1.Setting, err error, owed bool) error {
	err = errors.Wrapf(err, errUpdate, cr.Spec.ForProvider.Object)
	if !answered(err) {
		return err
	}
	if refused(err) {
		cr.Status.AtProvider.ReloadPending = owed
	}
	return errors.Join(err, e.reload(ctx, cr))
}

// refused reports whether the server refused the object itself (a SetError),
// which Stalwart decides before it writes, so it stored none of it.
func refused(err error) bool {
	var set *stalwart.SetError
	return errors.As(err, &set)
}

// answered reports whether the server finished answering a write, with an
// error or with an answer the client cannot use (an AnswerError), rather than
// the request failing on the way. Neither says the write was not stored:
// Stalwart writes the object and only then clears its caches
// (crates/jmap/src/registry/set.rs), and a failure there is a method error.
// So set keeps the reload owed after one, and sends it at once. After a
// request that failed on the way, a write the server is still running could
// land after the reload, so the reload waits for the next reconcile.
func answered(err error) bool {
	var method *stalwart.MethodError
	var answer *stalwart.AnswerError
	return refused(err) || errors.As(err, &method) || errors.As(err, &answer)
}

// desired decodes the spec's value, which must be an object of properties.
// The id is the object's, never a property to set.
func desired(v apiextensionsv1.JSON) (map[string]any, error) {
	var want map[string]any
	if decode(v.Raw, &want) != nil || want == nil {
		return nil, errors.New(errValue)
	}
	if _, ok := want["id"]; ok {
		return nil, errors.New(errValue)
	}
	// The server reads a name with a slash as a path into a property, which
	// the comparison with the live properties cannot follow.
	for k := range want {
		if strings.Contains(k, "/") {
			return nil, errors.New(errPath)
		}
	}
	return want, nil
}

// matching checks and converts the spec's match, which must name at least one property:
// an empty one would match every object. A name with dots becomes nested
// objects: certificate.filePath is the filePath of the certificate object. It
// may not look inside an object that is compared whole: a part of one never
// equals it, so nothing would match and Create would make another object.
func matching(m map[string]v1alpha1.MatchValue) (map[string]any, error) {
	match := make(map[string]any, len(m))
	for k, v := range m {
		path := strings.Split(k, ".")
		if path[0] == "id" || strings.Contains(k, "/") || slices.Contains(path, "") || !nest(match, path, string(v)) {
			return nil, errors.New(errMatch)
		}
		if slices.ContainsFunc(path[:len(path)-1], func(part string) bool { return replaced[part] }) {
			return nil, errors.New(errMatch)
		}
	}
	if len(match) == 0 {
		return nil, errors.New(errMatch)
	}
	return match, nil
}

// nest sets the property at path in object, making the objects it is in. It
// reports false if the path is taken, or runs through a text.
func nest(object map[string]any, path []string, value string) bool {
	last := len(path) - 1
	for _, k := range path[:last] {
		if object[k] == nil {
			object[k] = map[string]any{}
		}
		inner, ok := object[k].(map[string]any)
		if !ok {
			return false
		}
		object = inner
	}
	if _, taken := object[path[last]]; taken {
		return false
	}
	object[path[last]] = value
	return true
}

// decode decodes one JSON value and keeps each number's digits, which a
// float64 would round above 2^53.
func decode(raw []byte, v any) error {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	if err := d.Decode(v); err != nil {
		return err
	}
	if _, err := d.Token(); !errors.Is(err, io.EOF) {
		return errors.New("more than one JSON value")
	}
	return nil
}

// differing returns, sorted, the properties of want whose live value does
// not match. A property the server does not report counts as null.
func differing(want, live map[string]any) []string {
	var out []string
	for k, w := range want {
		if !subset(k, w, live[k]) {
			out = append(out, k)
		}
	}
	slices.Sort(out)
	return out
}

// replaced are the keys whose object is content, not a struct: its keys are
// data the spec states in full, so a key the spec leaves out is not a native
// default to keep but an entry that must not be there. An expression's
// branches are such a map, keyed "0", "1" and so on, and so are an account's
// aliases. The others are sets, which the management API writes as an object
// with the value true for each member: an address the server trusts, for example.
//
// They are listed by name, because values cannot tell a set from an object of
// switches: one that is all true today may not be after the next write.
var replaced = map[string]bool{
	"match": true,

	"acceptedAudiences":            true,
	"aliases":                      true,
	"bind":                         true,
	"defaultAdminRoleIds":          true,
	"defaultUserRoleIds":           true,
	"disabledPermissions":          true,
	"enabledPermissions":           true,
	"events":                       true,
	"grantTypes":                   true,
	"key":                          true,
	"mxHosts":                      true,
	"oauthScopes":                  true,
	"overrideProxyTrustedNetworks": true,
	"postLogoutRedirectUris":       true,
	"proxyTrustedNetworks":         true,
	"redirectUris":                 true,
	"requireScopes":                true,
	"roleIds":                      true,
	"scopes":                       true,
	"urlPrefix":                    true,
}

// subset reports whether live, the value under key, matches want. Strings,
// booleans, numbers, nulls and arrays must be equal, and so must an object
// under a replaced key. Any other object matches when every key it sets
// matches the live object's: keys it leaves out are not managed. A key the
// live object lacks counts as null.
func subset(key string, want, live any) bool {
	wm, ok := want.(map[string]any)
	if !ok || replaced[key] {
		return equal(want, live)
	}
	lm, ok := live.(map[string]any)
	if !ok {
		return false
	}
	for k, wv := range wm {
		if !subset(k, wv, lm[k]) {
			return false
		}
	}
	return true
}

// merge returns the value to send for one property: the desired value, or
// for an object the live object with the desired keys merged onto it, so
// that keys the spec leaves out keep their values. An object whose @type
// differs from the live one's is another variant and replaces it whole, and
// so does an object under a replaced key.
func merge(key string, want, live any) any {
	wm, ok := want.(map[string]any)
	lm, isMap := live.(map[string]any)
	if !ok || !isMap || replaced[key] {
		return want
	}
	if t, ok := wm[variantKey]; ok && !reflect.DeepEqual(t, lm[variantKey]) {
		return want
	}
	out := maps.Clone(lm)
	for k, wv := range wm {
		out[k] = merge(k, wv, lm[k])
	}
	return out
}

// equal reports whether two decoded JSON values are the same. Numbers are
// compared by value: integers exactly, so two that a float64 would round
// together differ, and other numbers as float64, so 100 and 1e2 match.
func equal(a, b any) bool {
	switch x := a.(type) {
	case json.Number:
		y, ok := b.(json.Number)
		return ok && sameNumber(string(x), string(y))
	case []any:
		y, ok := b.([]any)
		return ok && slices.EqualFunc(x, y, equal)
	case map[string]any:
		y, ok := b.(map[string]any)
		return ok && maps.EqualFunc(x, y, equal)
	default:
		return reflect.DeepEqual(a, b)
	}
}

// sameNumber reports whether two JSON number spellings have the same value,
// exactly: 9007199254740993e0 and 9007199254740992 differ, though no float64
// can tell them apart.
func sameNumber(a, b string) bool {
	if a == b {
		return true
	}
	x, okA := exactNumber(a)
	y, okB := exactNumber(b)
	return okA && okB && x.Cmp(y) == 0
}

// exactNumber parses a JSON number without rounding. It refuses an exponent
// of more than three digits, which no number Kubernetes or the server sends
// needs, so that no value can make it build a huge power of ten.
func exactNumber(s string) (*big.Rat, bool) {
	if i := strings.IndexAny(s, "eE"); i >= 0 && len(strings.TrimLeft(s[i+1:], "+-")) > 3 {
		return nil, false
	}
	return new(big.Rat).SetString(s)
}
