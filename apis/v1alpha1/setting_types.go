// SPDX-FileCopyrightText: 2026 The devantler-tech Authors and The Crossplane Authors
//
// SPDX-License-Identifier: Apache-2.0

package v1alpha1

import (
	"github.com/crossplane/crossplane-runtime/v2/pkg/resource"
	xpv2 "github.com/crossplane/crossplane/apis/v2/core/v2"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

var (
	_ resource.Managed     = &Setting{}
	_ resource.ManagedList = &SettingList{}
)

// A Reference fills one property with the ID the server gave an object.
type Reference struct {
	// Property is the name of the property to fill, at the top level of the
	// object. Without a placeholder it must not also be in value.
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=64
	// +kubebuilder:validation:Pattern=`^[a-z][A-Za-z0-9]*$`
	// +kubebuilder:validation:XValidation:rule="self != 'id'",message="the ID of the object itself cannot be set"
	Property string `json:"property"`

	// Placeholder puts the ID inside a longer text, such as the path in an
	// expression, instead of filling the whole property. The property must
	// then be in value or secretRefs, and each place this text appears in one of its texts,
	// but not in a name, gets the ID. If it appears nowhere, nothing is
	// written, unless the property is an empty object or array. Take the property out of value or secretRefs together with
	// this reference: without it, the placeholder is written as it is.
	// +optional
	// +kubebuilder:validation:MinLength=3
	// +kubebuilder:validation:MaxLength=64
	// +kubebuilder:validation:Pattern=`^[A-Z][A-Z0-9_]*$`
	Placeholder string `json:"placeholder,omitempty"`

	// Object is the type of the object whose ID is used, such as Domain.
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=64
	// +kubebuilder:validation:Pattern=`^[A-Z][A-Za-z0-9]{0,63}$`
	Object string `json:"object"`

	// Match picks that object by its properties, as the Setting's own match
	// does.
	// +kubebuilder:validation:MinProperties=1
	// +kubebuilder:validation:MaxProperties=8
	Match map[string]MatchValue `json:"match"`
}

// A SecretRef fills one property with a text from a Secret.
type SecretRef struct {
	// Property is the name of the property to fill, at the top level of the
	// object. It must not also be in value, nor in a reference without a
	// placeholder.
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=64
	// +kubebuilder:validation:Pattern=`^[a-z][A-Za-z0-9]*$`
	// +kubebuilder:validation:XValidation:rule="self != 'id'",message="the ID of the object itself cannot be set"
	Property string `json:"property"`

	// Name is the name of the Secret, in the Setting's own namespace.
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=253
	Name string `json:"name"`

	// Key is the key of the Secret that holds the text. The whole text is
	// used, a line break at its end included.
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=253
	Key string `json:"key"`

	// Format says what the text is. Text, the default, fills the property
	// with the text itself. JSON fills it with the one object or array the
	// text holds, such as an account's aliases.
	// +optional
	// +kubebuilder:default=Text
	Format SecretFormat `json:"format,omitempty"`
}

// SecretFormat is how a secretRef reads the text of its Secret.
// +kubebuilder:validation:Enum=Text;JSON
type SecretFormat string

// The formats of a Secret's text.
const (
	SecretFormatText SecretFormat = "Text"
	SecretFormatJSON SecretFormat = "JSON"
)

// A MatchValue is the text a property must have for an object to match.
// +kubebuilder:validation:MaxLength=1024
type MatchValue string

// SettingParameters are the configurable fields of a Setting.
// +kubebuilder:validation:XValidation:rule="has(self.match) == has(oldSelf.match) && (!has(self.match) || self.match == oldSelf.match)",message="spec.forProvider.match is immutable"
type SettingParameters struct {
	// Object is the type of a management object of the server, such as Http
	// or NetworkListener: the <Type> of x:<Type>. Immutable.
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=64
	// +kubebuilder:validation:Pattern=`^[A-Z][A-Za-z0-9]{0,63}$`
	// +kubebuilder:validation:XValidation:rule="self == oldSelf",message="spec.forProvider.object is immutable"
	Object string `json:"object"`

	// Match picks one object of a type that has several, such as
	// {"name": "imaps"} for a NetworkListener: the one whose properties have
	// exactly these texts. A name with dots is a property inside another:
	// {"certificate.filePath": "/etc/tls/tls.crt"} looks at filePath in the
	// certificate object. Leave match out for a singleton. The
	// provider looks for the object each time and never records the
	// server's ID. If none matches, the object is created from match and
	// value together, when the management policies allow Create. If several
	// match, nothing is written. Deleting a Setting never deletes the object.
	// Immutable.
	// +optional
	// +kubebuilder:validation:MinProperties=1
	// +kubebuilder:validation:MaxProperties=8
	Match map[string]MatchValue `json:"match,omitempty"`

	// References fill properties with the IDs the server gave other
	// objects, such as defaultDomainId in SystemSettings. The provider looks
	// each ID up on every reconcile. If an object is missing, or several
	// match, nothing is written.
	// +optional
	// +listType=map
	// +listMapKey=property
	// +kubebuilder:validation:MaxItems=16
	References []Reference `json:"references,omitempty"`

	// SecretRefs fill properties with private texts from Secrets in the
	// Setting's namespace, such as a relay's user name. The provider reads
	// them on every reconcile. If a Secret or key is missing, or its text is
	// empty, nothing is written. They are not for passwords and keys, which
	// Stalwart hides when they are read, so they would always differ: see
	// value.
	// +optional
	// +listType=map
	// +listMapKey=property
	// +kubebuilder:validation:MaxItems=16
	SecretRefs []SecretRef `json:"secretRefs,omitempty"`

	// Value holds the properties to manage, as the management API takes
	// them. Properties it leaves out are not managed. An object value is
	// compared and sent by the keys it sets, unless its @type differs from
	// the live one, in which case it replaces it. A set docs/settings.md names,
	// such as bind, and an expression's match object are compared
	// and sent whole. Never put a secret here:
	// Stalwart takes every secret property as a reference to an environment
	// variable or a file of the server, such as
	// {"@type": "EnvironmentVariable", "variableName": "RELAY_PASSWORD"}.
	// +kubebuilder:validation:Type=object
	// +kubebuilder:pruning:PreserveUnknownFields
	Value apiextensionsv1.JSON `json:"value"`
}

// SettingObservation is the observed state of a Setting. It never shows the
// live values, which can hold secrets set outside this resource.
type SettingObservation struct {
	// Differs lists the managed properties whose live value differs from
	// the spec, as of the last observation.
	// +listType=set
	Differs []string `json:"differs,omitempty"`
	// ReloadPending is true from the moment the provider writes to the
	// object until a reload of the server's settings succeeds: until then
	// the server may still serve its old settings. While it is true, the
	// Setting is not up to date, and the provider reloads again as long as
	// the management policies let it write: Update for a Setting with an
	// external name, Create for one with match or without an external name.
	// An Observe-only Setting keeps the mark but never reloads.
	ReloadPending bool `json:"reloadPending,omitempty"`
}

// A SettingSpec defines the desired state of a Setting.
type SettingSpec struct {
	xpv2.ManagedResourceSpec `json:",inline"`
	ForProvider              SettingParameters `json:"forProvider"`
}

// A SettingStatus represents the observed state of a Setting.
type SettingStatus struct {
	xpv2.ManagedResourceStatus `json:",inline"`
	AtProvider                 SettingObservation `json:"atProvider,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:printcolumn:name="READY",type="string",JSONPath=".status.conditions[?(@.type=='Ready')].status"
// +kubebuilder:printcolumn:name="SYNCED",type="string",JSONPath=".status.conditions[?(@.type=='Synced')].status"
// +kubebuilder:printcolumn:name="OBJECT",type="string",JSONPath=".spec.forProvider.object"
// +kubebuilder:printcolumn:name="EXTERNAL-NAME",type="string",JSONPath=".metadata.annotations.crossplane\\.io/external-name"
// +kubebuilder:printcolumn:name="AGE",type="date",JSONPath=".metadata.creationTimestamp"
// +kubebuilder:subresource:status
// +kubebuilder:resource:scope=Namespaced,categories={crossplane,managed,stalwart}

// A Setting is some of the properties of one management object of a Stalwart
// server: a singleton, such as Http, or the one object of another type that
// match picks. Creating a Setting sets the properties, after creating the
// object if none matches, and records the object type as the external name.
// Deleting it changes nothing on the server: the object keeps its last
// values.
type Setting struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   SettingSpec   `json:"spec"`
	Status SettingStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true

// SettingList contains a list of Setting.
type SettingList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []Setting `json:"items"`
}
