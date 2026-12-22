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

// SettingParameters are the configurable fields of a Setting.
type SettingParameters struct {
	// Object is the type of a singleton management object of the server,
	// such as Http or Authentication: the <Type> of x:<Type>. Immutable.
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=64
	// +kubebuilder:validation:Pattern=`^[A-Z][A-Za-z0-9]{0,63}$`
	// +kubebuilder:validation:XValidation:rule="self == oldSelf",message="spec.forProvider.object is immutable"
	Object string `json:"object"`

	// Value holds the properties to manage, as the management API takes
	// them. Properties it leaves out are not managed. An object value is
	// compared and sent by the keys it sets, unless its @type differs from
	// the live one, in which case it replaces it. A set, an object whose
	// values are all true, and an expression's match object are compared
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
	// the management policies let it write: Update, or for a Setting
	// without an external name also Create. An Observe-only Setting keeps
	// the mark but never reloads.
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

// A Setting is some of the properties of one singleton management object
// of a Stalwart server, such as Http. Every server always has every
// singleton, so creating a Setting sets the properties and records the
// object type as the external name. Deleting it changes nothing on the
// server: a singleton cannot be deleted, so it keeps its last values.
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
