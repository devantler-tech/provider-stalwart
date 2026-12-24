// SPDX-FileCopyrightText: 2026 The devantler-tech Authors and The Crossplane Authors
//
// SPDX-License-Identifier: Apache-2.0

package apis_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"k8s.io/apiextensions-apiserver/pkg/apis/apiextensions"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	structuralschema "k8s.io/apiextensions-apiserver/pkg/apiserver/schema"
	"k8s.io/apiextensions-apiserver/pkg/apiserver/schema/cel"
	"k8s.io/apiextensions-apiserver/pkg/apiserver/schema/defaulting"
	"k8s.io/apiextensions-apiserver/pkg/apiserver/schema/listtype"
	"k8s.io/apiextensions-apiserver/pkg/apiserver/schema/pruning"
	"k8s.io/apiextensions-apiserver/pkg/apiserver/validation"
	utiljson "k8s.io/apimachinery/pkg/util/json"
	"k8s.io/apimachinery/pkg/util/validation/field"
	utilyaml "k8s.io/apimachinery/pkg/util/yaml"
	celconfig "k8s.io/apiserver/pkg/apis/cel"
	"sigs.k8s.io/yaml"
)

const (
	group = "stalwart.m.crossplane.io"

	// unsupported is how the API server refuses a value outside an enum.
	unsupported = "Unsupported value"
)

// A crd validates objects of one kind as the API server does on create:
// defaulting, pruning of unknown fields, OpenAPI schema validation and the
// CEL rules (x-kubernetes-validations).
type crd struct {
	structural *structuralschema.Structural
	schema     validation.SchemaValidator
	cel        *cel.Validator
}

// loadCRDs reads the generated CRDs, keyed by apiVersion and kind.
func loadCRDs(t *testing.T) map[string]*crd {
	t.Helper()
	files, err := filepath.Glob(filepath.Join("..", "package", "crds", "*.yaml"))
	if err != nil || len(files) == 0 {
		t.Fatalf("no CRDs found under package/crds: %v", err)
	}
	out := map[string]*crd{}
	for _, f := range files {
		data, err := os.ReadFile(f) //nolint:gosec // Test fixture paths from the repository.
		if err != nil {
			t.Fatal(err)
		}
		def := &apiextensionsv1.CustomResourceDefinition{}
		if err := yaml.UnmarshalStrict(data, def); err != nil {
			t.Fatalf("%s: %v", f, err)
		}
		for _, v := range def.Spec.Versions {
			internal := &apiextensions.JSONSchemaProps{}
			if err := apiextensionsv1.Convert_v1_JSONSchemaProps_To_apiextensions_JSONSchemaProps(v.Schema.OpenAPIV3Schema, internal, nil); err != nil {
				t.Fatalf("%s: %v", f, err)
			}
			s, err := structuralschema.NewStructural(internal)
			if err != nil {
				t.Fatalf("%s: %v", f, err)
			}
			sv, _, err := validation.NewSchemaValidator(internal)
			if err != nil {
				t.Fatalf("%s: %v", f, err)
			}
			out[def.Spec.Group+"/"+v.Name+"/"+def.Spec.Names.Kind] = &crd{
				structural: s,
				schema:     sv,
				cel:        cel.NewValidator(s, true, celconfig.PerCallLimit),
			}
		}
	}
	return out
}

// validate returns every reason the API server would reject obj on create.
// obj must hold integers as int64, as the API server decodes them: see
// decode.
func (c *crd) validate(obj map[string]any) field.ErrorList {
	return c.validateUpdate(obj, nil)
}

// validateUpdate returns every reason the API server would reject obj, as
// an update of old when old is not nil, so that transition rules apply.
func (c *crd) validateUpdate(obj, old map[string]any) field.ErrorList {
	defaulting.Default(obj, c.structural)
	var errs field.ErrorList
	opts := structuralschema.UnknownFieldPathOptions{TrackUnknownFieldPaths: true}
	for _, p := range pruning.PruneWithOptions(obj, c.structural, true, opts) {
		errs = append(errs, field.Invalid(field.NewPath(p), nil, "unknown field"))
	}
	errs = append(errs, validation.ValidateCustomResource(nil, obj, c.schema)...)
	errs = append(errs, listtype.ValidateListSetsAndMaps(nil, c.structural, obj)...)
	var oldObj any
	if old != nil {
		defaulting.Default(old, c.structural)
		oldObj = old
	}
	celErrs, _ := c.cel.Validate(context.Background(), nil, c.structural, obj, oldObj, celconfig.RuntimeCELCostBudget)
	return append(errs, celErrs...)
}

// documents returns every YAML document of a file.
func documents(t *testing.T, path string) []map[string]any {
	t.Helper()
	f, err := os.Open(path) //nolint:gosec // Test fixture paths from the repository.
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close() //nolint:errcheck // Read-only file.
	var out []map[string]any
	dec := utilyaml.NewYAMLOrJSONDecoder(f, 4096)
	for {
		var raw json.RawMessage
		err := dec.Decode(&raw)
		if errors.Is(err, io.EOF) {
			return out
		}
		if err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		doc := decode(t, raw)
		if len(doc) > 0 {
			out = append(out, doc)
		}
	}
}

// decode decodes a JSON object as the API server does: integers become
// int64, which the CEL rules on integer fields need, not float64.
func decode(t *testing.T, raw []byte) map[string]any {
	t.Helper()
	obj := map[string]any{}
	if string(raw) == "null" {
		return obj
	}
	if err := utiljson.Unmarshal(raw, &obj); err != nil {
		t.Fatal(err)
	}
	return obj
}

func key(obj map[string]any) string {
	apiVersion, _ := obj["apiVersion"].(string)
	kind, _ := obj["kind"].(string)
	return apiVersion + "/" + kind
}

// TestExamples validates every manifest of this provider's API group under
// examples/ against the generated CRDs, and requires an example of each kind.
func TestExamples(t *testing.T) {
	crds := loadCRDs(t)
	seen := map[string]bool{}
	err := filepath.WalkDir(filepath.Join("..", "examples"), func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".yaml") {
			return err
		}
		for _, doc := range documents(t, path) {
			if !strings.HasPrefix(key(doc), group+"/") {
				continue
			}
			c, ok := crds[key(doc)]
			if !ok {
				t.Errorf("%s: no CRD for %s", path, key(doc))
				continue
			}
			for _, e := range c.validate(doc) {
				t.Errorf("%s: %s", path, e)
			}
			seen[key(doc)] = true
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for k := range crds {
		if !strings.HasSuffix(k, "/ProviderConfigUsage") && !seen[k] {
			t.Errorf("no example of %s under examples/", k)
		}
	}
}

// manifest decodes a manifest of this provider's API group and gives it
// metadata.
func manifest(t *testing.T, m string) map[string]any {
	t.Helper()
	raw, err := yaml.YAMLToJSON([]byte(m))
	if err != nil {
		t.Fatal(err)
	}
	obj := decode(t, raw)
	obj["apiVersion"] = group + "/v1alpha1"
	if _, ok := obj["metadata"]; !ok {
		obj["metadata"] = map[string]any{"name": "example", "namespace": "mail"}
	}
	return obj
}

func wantErrors(t *testing.T, errs field.ErrorList, wantErr string) {
	t.Helper()
	if wantErr == "" {
		if len(errs) > 0 {
			t.Fatalf("validation errors = %v, want none", errs)
		}
		return
	}
	if len(errs) == 0 || !strings.Contains(errs.ToAggregate().Error(), wantErr) {
		t.Fatalf("validation errors = %v, want one containing %q", errs, wantErr)
	}
}

// TestValidation proves the CRDs' field rules and CEL rules on create.
func TestValidation(t *testing.T) {
	crds := loadCRDs(t)
	const (
		cpc = `{kind: ClusterProviderConfig, metadata: {name: default}, spec: {`
		pc  = `{kind: ProviderConfig, spec: {credentials: {source: Secret, secretRef: `
	)
	cases := map[string]struct {
		manifest string
		wantErr  string
	}{
		"Setting": {
			manifest: `{kind: Setting, spec: {forProvider: {object: Http, value: {usePermissiveCors: true, rateLimitAnonymous: {count: 100}}}}}`,
		},
		"SettingSecretReference": {
			manifest: `{kind: Setting, spec: {forProvider: {object: Authentication, value: {secret: {"@type": EnvironmentVariable, variableName: KEY}}}}}`,
		},
		"SettingEmptyValue": {
			manifest: `{kind: Setting, spec: {forProvider: {object: Http, value: {}}}}`,
		},
		"SettingStringValue": {
			manifest: `{kind: Setting, spec: {forProvider: {object: Http, value: "off"}}}`,
			wantErr:  "spec.forProvider.value: Invalid value",
		},
		"SettingWithoutValue": {
			manifest: `{kind: Setting, spec: {forProvider: {object: Http}}}`,
			wantErr:  "spec.forProvider.value: Required value",
		},
		"SettingWithoutObject": {
			manifest: `{kind: Setting, spec: {forProvider: {value: {}}}}`,
			wantErr:  "spec.forProvider.object: Required value",
		},
		"SettingLowercaseObject": {
			manifest: `{kind: Setting, spec: {forProvider: {object: http, value: {}}}}`,
			wantErr:  "spec.forProvider.object in body should match",
		},
		"SettingObjectNamingAMethod": {
			manifest: `{kind: Setting, spec: {forProvider: {object: Http/set, value: {}}}}`,
			wantErr:  "spec.forProvider.object in body should match",
		},
		"SettingReference": {
			manifest: `{kind: Setting, spec: {forProvider: {object: SystemSettings, value: {}, references: [{property: defaultDomainId, object: Domain, match: {name: a}}]}}}`,
		},
		"SettingReferenceTwice": {
			manifest: `{kind: Setting, spec: {forProvider: {object: SystemSettings, value: {}, references: [{property: a, object: Domain, match: {name: a}}, {property: a, object: Domain, match: {name: b}}]}}}`,
			wantErr:  "Duplicate value",
		},
		"SettingReferenceToOwnID": {
			manifest: `{kind: Setting, spec: {forProvider: {object: SystemSettings, value: {}, references: [{property: id, object: Domain, match: {name: a}}]}}}`,
			wantErr:  "the ID of the object itself cannot be set",
		},
		"SettingSecretRef": {
			manifest: `{kind: Setting, spec: {forProvider: {object: MtaRoute, match: {name: a}, value: {}, secretRefs: [{property: authUsername, name: login, key: username}]}}}`,
		},
		"SettingSecretRefJSON": {
			manifest: `{kind: Setting, spec: {forProvider: {object: Account, match: {name: a}, value: {}, secretRefs: [{property: aliases, name: account, key: aliases, format: JSON}]}}}`,
		},
		"SettingSecretRefUnknownFormat": {
			manifest: `{kind: Setting, spec: {forProvider: {object: Account, match: {name: a}, value: {}, secretRefs: [{property: aliases, name: account, key: aliases, format: YAML}]}}}`,
			wantErr:  "Unsupported value",
		},
		"SettingSecretRefToOwnID": {
			manifest: `{kind: Setting, spec: {forProvider: {object: MtaRoute, match: {name: a}, value: {}, secretRefs: [{property: id, name: login, key: username}]}}}`,
			wantErr:  "the ID of the object itself cannot be set",
		},
		"SettingReferenceEmptyMatch": {
			manifest: `{kind: Setting, spec: {forProvider: {object: SystemSettings, value: {}, references: [{property: a, object: Domain, match: {}}]}}}`,
			wantErr:  "at least 1 properties",
		},

		"ProviderConfig": {
			manifest: pc + `{name: stalwart, key: api-key}}}}`,
		},
		"ProviderConfigSecretInOtherNamespace": {
			manifest: pc + `{name: stalwart, namespace: other, key: api-key}}}}`,
			wantErr:  "spec.credentials.secretRef.namespace: Invalid value: null: unknown field",
		},
		"ProviderConfigWithoutKey": {
			manifest: pc + `{name: stalwart}}}}`,
			wantErr:  "spec.credentials.secretRef.key: Required value",
		},
		"ProviderConfigOtherSource": {
			manifest: `{kind: ProviderConfig, spec: {credentials: {source: Environment, secretRef: {name: stalwart, key: api-key}}}}`,
			wantErr:  unsupported,
		},
		"ProviderConfigServerURL": {
			manifest: `{kind: ProviderConfig, spec: {serverUrl: "https://evil.example", credentials: {source: Secret, secretRef: {name: stalwart, key: api-key}}}}`,
			wantErr:  "spec.serverUrl: Invalid value: null: unknown field",
		},
		"ClusterProviderConfig": {
			manifest: cpc + `allowedNamespaces: [mail], credentials: {source: Secret, secretRef: {namespace: crossplane-system, name: stalwart, key: api-key}}}}`,
		},
		"ClusterProviderConfigNoNamespaces": {
			manifest: cpc + `allowedNamespaces: [], credentials: {source: Secret, secretRef: {namespace: crossplane-system, name: stalwart, key: api-key}}}}`,
			wantErr:  "spec.allowedNamespaces: Invalid value: 0: spec.allowedNamespaces in body should have at least 1 items",
		},
		"ClusterProviderConfigWithoutNamespaces": {
			manifest: cpc + `credentials: {source: Secret, secretRef: {namespace: crossplane-system, name: stalwart, key: api-key}}}}`,
			wantErr:  "spec.allowedNamespaces: Required value",
		},
		"ClusterProviderConfigWildcardNamespace": {
			manifest: cpc + `allowedNamespaces: ["*"], credentials: {source: Secret, secretRef: {namespace: crossplane-system, name: stalwart, key: api-key}}}}`,
			wantErr:  "spec.allowedNamespaces[0] in body should match",
		},
		"ClusterProviderConfigWithoutSecretNamespace": {
			manifest: cpc + `allowedNamespaces: [a], credentials: {source: Secret, secretRef: {name: stalwart, key: api-key}}}}`,
			wantErr:  "spec.credentials.secretRef.namespace: Required value",
		},
		"ClusterProviderConfigOtherSource": {
			manifest: cpc + `allowedNamespaces: [a], credentials: {source: InjectedIdentity, secretRef: {namespace: crossplane-system, name: stalwart, key: api-key}}}}`,
			wantErr:  unsupported,
		},
		"ClusterProviderConfigServerURL": {
			manifest: cpc + `allowedNamespaces: [a], serverUrl: "https://evil.example", credentials: {source: Secret, secretRef: {namespace: crossplane-system, name: stalwart, key: api-key}}}}`,
			wantErr:  "spec.serverUrl: Invalid value: null: unknown field",
		},
		"ProviderConfigNameOf63": {
			manifest: `{kind: ProviderConfig, metadata: {name: ` + strings.Repeat("a", 63) + `}, spec: {credentials: {source: Secret, secretRef: {name: stalwart, key: api-key}}}}`,
		},
		"ProviderConfigNameOf64": {
			manifest: `{kind: ProviderConfig, metadata: {name: ` + strings.Repeat("a", 64) + `}, spec: {credentials: {source: Secret, secretRef: {name: stalwart, key: api-key}}}}`,
			wantErr:  "metadata.name must be at most 63 characters",
		},
		"ClusterProviderConfigNameOf64": {
			manifest: `{kind: ClusterProviderConfig, metadata: {name: ` + strings.Repeat("a", 64) + `}, spec: {allowedNamespaces: [a], credentials: {source: Secret, secretRef: {namespace: crossplane-system, name: stalwart, key: api-key}}}}`,
			wantErr:  "metadata.name must be at most 63 characters",
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			obj := manifest(t, tc.manifest)
			c, ok := crds[key(obj)]
			if !ok {
				t.Fatalf("no CRD for %s", key(obj))
			}
			wantErrors(t, c.validate(obj), tc.wantErr)
		})
	}
}

// TestTransitionRules proves the rules that guard the fields that name the
// object a managed resource manages.
func TestTransitionRules(t *testing.T) {
	const matchImmutable = "spec.forProvider.match is immutable"
	crds := loadCRDs(t)
	cases := map[string]struct {
		old, new string
		wantErr  string
	}{
		"SettingValueChanged": {
			old: `{kind: Setting, spec: {forProvider: {object: Http, value: {usePermissiveCors: true}}}}`,
			new: `{kind: Setting, spec: {forProvider: {object: Http, value: {usePermissiveCors: false, rateLimitAnonymous: {count: 5}}}}}`,
		},
		"SettingObjectChanged": {
			old:     `{kind: Setting, spec: {forProvider: {object: Http, value: {}}}}`,
			new:     `{kind: Setting, spec: {forProvider: {object: Authentication, value: {}}}}`,
			wantErr: "spec.forProvider.object is immutable",
		},
		"SettingMatchKept": {
			old: `{kind: Setting, spec: {forProvider: {object: Domain, match: {name: a, protocol: b}, value: {}}}}`,
			new: `{kind: Setting, spec: {forProvider: {object: Domain, match: {protocol: b, name: a}, value: {x: 1}}}}`,
		},
		"SettingMatchChanged": {
			old:     `{kind: Setting, spec: {forProvider: {object: Domain, match: {name: a}, value: {}}}}`,
			new:     `{kind: Setting, spec: {forProvider: {object: Domain, match: {name: b}, value: {}}}}`,
			wantErr: matchImmutable,
		},
		"SettingMatchKeyReplaced": {
			old:     `{kind: Setting, spec: {forProvider: {object: NetworkListener, match: {name: smtp}, value: {}}}}`,
			new:     `{kind: Setting, spec: {forProvider: {object: NetworkListener, match: {protocol: imap}, value: {}}}}`,
			wantErr: matchImmutable,
		},
		"SettingMatchAdded": {
			old:     `{kind: Setting, spec: {forProvider: {object: Domain, value: {}}}}`,
			new:     `{kind: Setting, spec: {forProvider: {object: Domain, match: {name: a}, value: {}}}}`,
			wantErr: matchImmutable,
		},
		"SettingMatchRemoved": {
			old:     `{kind: Setting, spec: {forProvider: {object: Domain, match: {name: a}, value: {}}}}`,
			new:     `{kind: Setting, spec: {forProvider: {object: Domain, value: {}}}}`,
			wantErr: matchImmutable,
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			old, obj := manifest(t, tc.old), manifest(t, tc.new)
			c, ok := crds[key(obj)]
			if !ok {
				t.Fatalf("no CRD for %s", key(obj))
			}
			wantErrors(t, c.validateUpdate(obj, old), tc.wantErr)
		})
	}
}
