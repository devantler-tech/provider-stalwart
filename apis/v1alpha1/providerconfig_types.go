// SPDX-FileCopyrightText: 2026 The devantler-tech Authors and The Crossplane Authors
//
// SPDX-License-Identifier: Apache-2.0

package v1alpha1

import (
	resource "github.com/crossplane/crossplane-runtime/v2/pkg/resource"
	xpv2 "github.com/crossplane/crossplane/apis/v2/core/v2"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// interface checks to ensure our types conform to the crossplane-runtime interfaces
var (
	_ resource.ProviderConfig           = &ProviderConfig{}
	_ resource.ProviderConfig           = &ClusterProviderConfig{}
	_ resource.TypedProviderConfigUsage = &ProviderConfigUsage{}
	_ resource.ProviderConfigUsageList  = &ProviderConfigUsageList{}
)

// A ProviderConfigStatus defines the status of a ProviderConfig or a
// ClusterProviderConfig.
type ProviderConfigStatus struct {
	xpv2.ProviderConfigStatus `json:",inline"`
}

// A LocalCredentialsSecretRef names the key of a Secret in the
// ProviderConfig's own namespace that holds a Stalwart API key.
type LocalCredentialsSecretRef struct {
	// Name of the Secret.
	// +kubebuilder:validation:MinLength=1
	Name string `json:"name"`

	// Key of the Secret whose value is the Stalwart API key.
	// +kubebuilder:validation:MinLength=1
	Key string `json:"key"`
}

// A CredentialsSecretRef names the key of a Secret that holds a Stalwart
// API key.
type CredentialsSecretRef struct {
	// Name of the Secret.
	// +kubebuilder:validation:MinLength=1
	Name string `json:"name"`

	// Namespace of the Secret.
	// +kubebuilder:validation:MinLength=1
	Namespace string `json:"namespace"`

	// Key of the Secret whose value is the Stalwart API key.
	// +kubebuilder:validation:MinLength=1
	Key string `json:"key"`
}

// ProviderCredentials locate the Stalwart API key of a ProviderConfig.
type ProviderCredentials struct {
	// Source of the API key. Only Secret is supported: the key is the
	// value of secretRef.key in a Secret of the ProviderConfig's own
	// namespace.
	// +kubebuilder:validation:Enum=Secret
	Source xpv2.CredentialsSource `json:"source"`

	// SecretRef names the Secret key that holds the API key.
	SecretRef LocalCredentialsSecretRef `json:"secretRef"`
}

// ClusterProviderCredentials locate the Stalwart API key of a
// ClusterProviderConfig.
type ClusterProviderCredentials struct {
	// Source of the API key. Only Secret is supported: the key is the
	// value of secretRef.key. The server URL is not a setting: it is fixed
	// by the provider's command line.
	// +kubebuilder:validation:Enum=Secret
	Source xpv2.CredentialsSource `json:"source"`

	// SecretRef names the Secret key that holds the API key.
	SecretRef CredentialsSecretRef `json:"secretRef"`
}

// A ProviderConfigSpec defines the desired state of a ProviderConfig.
type ProviderConfigSpec struct {
	// Credentials locate the Stalwart API key.
	Credentials ProviderCredentials `json:"credentials"`
}

// A ClusterProviderConfigSpec defines the desired state of a
// ClusterProviderConfig.
type ClusterProviderConfigSpec struct {
	// AllowedNamespaces lists the namespaces whose managed resources may use
	// this ClusterProviderConfig. The provider refuses a managed resource in
	// any other namespace before it reads the key or calls Stalwart.
	// Whoever can create these managed resources can change every setting
	// the key may change, so list only namespaces whose writers you trust with
	// that.
	// +kubebuilder:validation:MinItems=1
	// +kubebuilder:validation:items:MinLength=1
	// +kubebuilder:validation:items:MaxLength=63
	// +kubebuilder:validation:items:Pattern=`^[a-z0-9]([-a-z0-9]*[a-z0-9])?$`
	// +listType=set
	AllowedNamespaces []string `json:"allowedNamespaces"`

	// Credentials locate the Stalwart API key.
	Credentials ClusterProviderCredentials `json:"credentials"`
}

// +kubebuilder:object:root=true
// +kubebuilder:storageversion
// +kubebuilder:subresource:status
// +kubebuilder:printcolumn:name="AGE",type="date",JSONPath=".metadata.creationTimestamp"
// +kubebuilder:printcolumn:name="SECRET-NAME",type="string",JSONPath=".spec.credentials.secretRef.name",priority=1
// +kubebuilder:resource:scope=Namespaced,categories={crossplane,provider,stalwart}
// +kubebuilder:validation:XValidation:rule="self.metadata.name.size() <= 63",message="metadata.name must be at most 63 characters: the provider records it in a label"

// A ProviderConfig configures how the Stalwart provider authenticates for
// the managed resources of its own namespace: with the API key in a Secret
// of that namespace.
type ProviderConfig struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   ProviderConfigSpec   `json:"spec"`
	Status ProviderConfigStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true

// ProviderConfigList contains a list of ProviderConfig.
type ProviderConfigList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []ProviderConfig `json:"items"`
}

// +kubebuilder:object:root=true
// +kubebuilder:storageversion
// +kubebuilder:printcolumn:name="AGE",type="date",JSONPath=".metadata.creationTimestamp"
// +kubebuilder:printcolumn:name="CONFIG-NAME",type="string",JSONPath=".providerConfigRef.name"
// +kubebuilder:printcolumn:name="RESOURCE-KIND",type="string",JSONPath=".resourceRef.kind"
// +kubebuilder:printcolumn:name="RESOURCE-NAME",type="string",JSONPath=".resourceRef.name"
// +kubebuilder:resource:scope=Namespaced,categories={crossplane,provider,stalwart}

// A ProviderConfigUsage indicates that a resource is using a ProviderConfig
// or a ClusterProviderConfig. There is deliberately no cluster scoped usage
// type: usages always live in the namespace of the managed resource that
// created them, and record which kind of config they refer to.
type ProviderConfigUsage struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	xpv2.TypedProviderConfigUsage `json:",inline"`
}

// +kubebuilder:object:root=true

// ProviderConfigUsageList contains a list of ProviderConfigUsage
type ProviderConfigUsageList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []ProviderConfigUsage `json:"items"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:printcolumn:name="AGE",type="date",JSONPath=".metadata.creationTimestamp"
// +kubebuilder:printcolumn:name="SECRET-NAME",type="string",JSONPath=".spec.credentials.secretRef.name",priority=1
// +kubebuilder:resource:scope=Cluster,categories={crossplane,provider,stalwart}
// +kubebuilder:validation:XValidation:rule="self.metadata.name.size() <= 63",message="metadata.name must be at most 63 characters: the provider records it in a label"

// A ClusterProviderConfig configures how the Stalwart provider authenticates
// for managed resources of the namespaces in spec.allowedNamespaces: with the
// API key in the Secret it names.
type ClusterProviderConfig struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   ClusterProviderConfigSpec `json:"spec"`
	Status ProviderConfigStatus      `json:"status,omitempty"`
}

// +kubebuilder:object:root=true

// ClusterProviderConfigList contains a list of ClusterProviderConfig.
type ClusterProviderConfigList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []ClusterProviderConfig `json:"items"`
}
