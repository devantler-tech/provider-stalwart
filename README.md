# provider-stalwart

`provider-stalwart` lets you manage the settings of a [Stalwart](https://stalw.art) mail server as
Kubernetes resources. It is for people who already run [Crossplane](https://crossplane.io/), a
Kubernetes add-on that keeps external systems in line with resources you declare, and who want the
server's configuration in Git instead of set by hand in its web administration or by a script that
runs when the server starts.

It is a native Crossplane *provider*, the plug-in that teaches Crossplane one external system. It
talks to Stalwart's JMAP management API (`POST /jmap` with the `urn:stalwart:jmap` capability),
which Stalwart 1.x uses for all of its configuration, with an API key from a Secret.

| Kind      | Manages                                                                                                                       |
|-----------|-------------------------------------------------------------------------------------------------------------------------------|
| `Setting` | the properties you choose of one settings object: a singleton, such as `Http`, or one of several, such as a `NetworkListener` |

It is namespaced, in the API group `stalwart.m.crossplane.io/v1alpha1`. A property can
also hold the ID the server gave another object.

This manages two properties of the server's `Http` settings and leaves the rest alone:

```yaml
apiVersion: stalwart.m.crossplane.io/v1alpha1
kind: Setting
metadata:
  name: http
  namespace: mail
spec:
  managementPolicies: ["Observe", "Create", "Update"]
  forProvider:
    object: Http
    value:
      usePermissiveCors: false
      rateLimitAnonymous:
        count: 100
```

## Install

Browse published package versions on the [Upbound Marketplace](https://marketplace.upbound.io/providers/devantler-tech/provider-stalwart).

You need a Kubernetes cluster with Crossplane v2 installed and a Stalwart 1.x server the provider
can reach. Download [`examples/install.yaml`](examples/install.yaml), which names a recent
[release](https://github.com/devantler-tech/provider-stalwart/releases), change the server URL to
yours, and apply it:

```sh
curl -fsSLO https://raw.githubusercontent.com/devantler-tech/provider-stalwart/main/examples/install.yaml
# Edit --server-url in install.yaml, then:
kubectl apply -f install.yaml
kubectl get providers.pkg.crossplane.io provider-stalwart
```

The provider is ready when the last command shows `INSTALLED` and `HEALTHY` as `True` and its
pod stays `Ready` without restarting. You can [verify the package](#verify-the-package-before-installing)
before applying the file.

The provider sends its API keys only to the server its `--server-url` argument names, which the example
sets through a `DeploymentRuntimeConfig`. The URL must use `https`. **Let only cluster admins write the
provider's `Provider` and `DeploymentRuntimeConfig`,** because whoever can write those decides where the
keys go. [The server URL](docs/operation.md#the-server-url) covers plain `http` inside the cluster.

Crossplane turns on a provider's resource types only when a `ManagedResourceActivationPolicy`
activates them. The default policy that Crossplane installs activates every type. If your Crossplane
installation disables or replaces that default, apply a policy that activates them:

```yaml
apiVersion: apiextensions.crossplane.io/v1alpha1
kind: ManagedResourceActivationPolicy
metadata:
  name: provider-stalwart
spec:
  activate:
    - "*.stalwart.m.crossplane.io"
```

### Verify the package before installing

After downloading `install.yaml`, use [Cosign](https://docs.sigstore.dev/cosign/system_config/installation/)
3 to check the package against the GitHub workflow that signed its release:

```sh
package=$(awk '
  $1 == "package:" &&
  $2 ~ "^ghcr[.]io/devantler-tech/provider-stalwart:v[0-9]+[.][0-9]+[.][0-9]+$" {print $2}
' install.yaml)
version=${package##*:}
test -n "$version" && cosign verify \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com \
  --certificate-identity "https://github.com/devantler-tech/provider-stalwart/.github/workflows/publish-provider-package.yml@refs/tags/$version" \
  "$package"
```

After verification succeeds, take `docker-manifest-digest` from Cosign's output. Replace `:<version>`
at the end of `spec.package` in `install.yaml` with `@<digest>`. Set `--server-url` and apply the file
as above to install the exact package you verified.

## Configure

### 1. An API key

Create an API key in Stalwart for an account whose role may read and change the settings objects
you manage and reload the settings. Resources that only observe
(`spec.managementPolicies: [Observe]`) need only read access.

The provider reads the key from a Secret; the value of the key is the API key itself. Keep the real
key out of Git, for example with SOPS or an external secret store. It never appears in the
provider's logs, conditions or events.

### 2. A ClusterProviderConfig or a ProviderConfig

Managed resources use the `ClusterProviderConfig` named `default` unless they set
`spec.providerConfigRef`. Start from
[`clusterproviderconfig.yaml`](examples/providerconfig/clusterproviderconfig.yaml) and
[`secret.yaml`](examples/providerconfig/secret.yaml). A namespaced
[`ProviderConfig`](examples/providerconfig/providerconfig.yaml) serves only its own namespace.

Whoever may use a config acts with its key, so decide who may:

- **Whoever can create a `Setting` can change every setting the key may change,** and test guesses at
  their values even with only `Observe`. In `spec.allowedNamespaces`, list only namespaces that platform
  admins alone can write to.
- **Whoever can create or change a `ProviderConfig` can make the provider send any Secret of that
  namespace to the server.** Grant that right only to whoever may use every Secret there.
- **Let only cluster admins write `ClusterProviderConfig`s,** which can name a Secret in any namespace.

Before you narrow the list, replace a key or delete a config, read
[Provider configs and who may use them](docs/operation.md#provider-configs-and-who-may-use-them): the
order of the steps matters, and deleting a config does not revoke its key.

## Use

The examples live in the namespace `mail`, the one the example `ClusterProviderConfig` allows. Start
from [`setting.yaml`](examples/setting.yaml), which manages two properties of `Http`, or
[`setting-match.yaml`](examples/setting-match.yaml), which manages one listener.
Create the namespace first if it does not exist yet:

```sh
kubectl create namespace mail
```

[The `Setting` resource](docs/settings.md) explains how to pick one of several objects, refer to
another object, use a secret, take a change back, and only observe. Give each managed property one
writer across Crossplane and Stalwart's web administration. See
[Avoid overlapping edits](docs/settings.md#avoid-overlapping-edits) before sharing or handing off a
property. Never put a secret in `value`: name an environment variable or a file of the server instead.

## Deleting

**Deleting a `Setting` changes nothing in Stalwart:** the object keeps its last values. To restore a
default, set it explicitly first.

The provider forgets a reload it still owes when its `Setting` is deleted, so make the `Setting`
Observe-only first and wait until no reload is pending. [Deleting](docs/operation.md#deleting) has the
exact steps.

## Operate

**Do not change `--server-url` or a key on its own to move to another server:** the provider would send
one server's key to the other. Follow [Move the provider to another server](docs/move-server.md).

[Operate](docs/operation.md#operate) covers polling, the number of requests, leader election and what
the provider logs.

## Maintainer and integration help

[Devantler Tech](https://devantler.tech/about/) maintains this provider. For help connecting your
mail server's settings to your other systems, see its
[systems integration service](https://devantler.tech/integrations/).

## Contribute

Build and test with `make` (see [`AGENTS.md`](AGENTS.md) for the layout and the checks a change must
pass). The generated files under `apis/v1alpha1/zz_generated.*` and `package/crds/` come from
`make generate`; never edit them by hand.

## Report a bug

Open an [issue](https://github.com/devantler-tech/provider-stalwart/issues). Report a security
vulnerability privately through
[Report a vulnerability](https://github.com/devantler-tech/provider-stalwart/security/advisories/new)
instead.

## License

Apache-2.0, see [`LICENSE`](LICENSE).
