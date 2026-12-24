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
pod stays `Ready` without restarting.

The provider sends its API keys to one server only: the one its required `--server-url` argument
names, such as `https://mail.example.com`, which the example sets through a
`DeploymentRuntimeConfig`. No `ProviderConfig`, managed resource or environment variable can change
it, so whoever can write those cannot send a key elsewhere. Whoever can write the provider's
`DeploymentRuntimeConfig` or `Provider` can, so let only cluster admins write them. The provider
follows no redirects.

The URL must use `https`, because the API key travels in every request. To reach the server inside
the cluster over plain `http` instead, such as `http://stalwart.mail.svc:8080`, also pass
`--allow-http`, but only where the network path is encrypted below HTTP, for example by a cluster
network that encrypts the traffic between pods. Without that, anyone who can see the traffic can
take the key. The provider ignores `HTTP_PROXY`, `HTTPS_PROXY` and `NO_PROXY`, so a request goes
straight to the URL and never through a proxy that would see the key.

The provider checks one resource for drift at a time, whatever `--max-reconcile-rate` says, because
a Stalwart server refuses an account's requests above a small number in flight. A write does not
wait for a check, so at most one check and one write are in flight together. When the server
refuses a request, the error names the HTTP status and the problem type the server gave, such as
`urn:ietf:params:jmap:error:limit`, and never the server's free text.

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
`spec.providerConfigRef`. Whoever can create a managed resource of this provider can change every
setting the API key may change, and, even with only `Observe`, read them: a `Setting`'s status says
whether each property matches the value its spec gives, so its author can test a guess at any value
the key can read. So a `ClusterProviderConfig` lists the namespaces whose resources
may use it in `spec.allowedNamespaces`, and the provider refuses every other namespace before it
reads the key. List only namespaces that platform admins alone can write to. A reconcile that
passed the list just before you narrowed it can still read the key after that, so when you narrow
the list and also replace the key, put the new key in a Secret the old list never named, rather
than in the old one. Narrow the list first, or in the same update that changes `secretRef`: if
you change `secretRef` first, the namespace you are about to remove can read the new key until
you do. A config's name may be at most 63 characters, as the provider records it in a label. See
[`examples/providerconfig/clusterproviderconfig.yaml`](examples/providerconfig/clusterproviderconfig.yaml)
and [`secret.yaml`](examples/providerconfig/secret.yaml).

A namespaced `ProviderConfig` instead serves only the resources of its own namespace, from a Secret
in that namespace; resources choose it with `providerConfigRef: {kind: ProviderConfig, name: …}`. See
[`examples/providerconfig/providerconfig.yaml`](examples/providerconfig/providerconfig.yaml).
The provider sends the value a config names to the server as its bearer token, even just to
observe, and whatever that value is. Whoever can create a `ProviderConfig` and a `Setting` in a
namespace can make it send any Secret value there, even without the right to read that Secret, and
act with it when it is a Stalwart key. Grant those rights only to whoever may use every Secret in
that namespace. Editing a `ProviderConfig` that a `Setting` already uses is that right on its own:
at its next reconcile the `Setting` sends the Secret the edit names, even with only `Observe`. So
grant write on `ProviderConfig`s only to whoever may use every Secret in that namespace, whoever
writes the `Setting`s. A `ClusterProviderConfig` can name a Secret in any namespace the provider
may read, so let only cluster admins write `ClusterProviderConfig`s.

Once you delete a config, the provider refuses it at the start of every later reconcile, even
while its usages keep it present, so a `Setting` that still owes a reload through it can no longer
send it. A reconcile already running keeps its client and may still write or reload, so deleting a
config does not revoke its key: revoke the key in Stalwart for that. Before you delete a config,
first make each `Setting` that uses it Observe-only and wait until its `Synced` condition's
`observedGeneration` equals its `metadata.generation`, so that none writes any more. Then check
that none has `status.atProvider.reloadPending` set; if one has, reload the server's settings
yourself. You can also point those `Setting`s at another config for the same server. Deleting
the `Setting` does not send the reload.

## Use

The examples live in the namespace `mail`, the one the example `ClusterProviderConfig` allows. Start
from [`setting.yaml`](examples/setting.yaml), which manages two properties of `Http`, or
[`setting-match.yaml`](examples/setting-match.yaml), which manages one listener.
Create the namespace first if it does not exist yet:

```sh
kubectl create namespace mail
```

[The `Setting` resource](docs/settings.md) explains how to pick one of several objects, refer to
another object, use a secret, take a change back, and only observe. Read it before you manage a
property that more than one `Setting` or person changes. Never put a secret in `value`: name an
environment variable or a file of the server instead.

## Deleting

Deleting a `Setting` changes nothing in Stalwart: the object keeps its last values. A singleton
cannot be deleted, and the provider never deletes another object either, because that can lose data:
delete it in Stalwart yourself. The `Setting`'s deletion never waits on the server, so it finishes even when the
server, the provider config or the key is gone. To restore a default, set it explicitly in a
`Setting` whose management policies let it write, and wait until the `Setting` is up to date for
that change before you take its write access away or delete it: its `Synced` condition is `True`
with an `observedGeneration` equal to the new `metadata.generation`, `status.atProvider.differs`
is empty and no reload is pending. An older status can still say up to date, and then the
provider may never write the default; when the spec already held the default, check the value in
Stalwart itself, as when you
[take a change back](docs/settings.md#take-a-change-back). As there, the checks also pass when another writer
stored the default without reloading, so unless you know the provider wrote it, reload the
server's settings yourself before you make the `Setting` Observe-only or delete it.

The provider forgets a reload it still owes when its `Setting` is deleted. Before you delete a
`Setting`, take its write access away: make it Observe-only, wait until the
`Synced` condition's `observedGeneration` equals its `metadata.generation`, and then check that
`status.atProvider.reloadPending` is not `true`. Otherwise, reload the server's settings yourself
after the deletion.

## Operate

The provider polls each resource every 5 minutes by default (`--poll`). Observing a `Setting` costs
one request, to read the singleton, or two with `match`, to list the objects and read them. A change
reads the object again right before writing, updates it, and reloads the settings: four requests in
all for a singleton and six with `match`; before the update and after the
reload it also writes the `Setting`'s status to Kubernetes.

Leader election is on by default (`--leader-election`), so only one provider pod writes and reloads
at a time, even while a rollout runs an old and a new pod side by side. A stopping pod gives up the
lease at once. Turn it off only to run the provider outside a cluster, as `make run` does, and
stop every other provider instance for that server first: without the lease, two instances write
side by side and can remove each other's keys.

The provider reads a key Secret directly when it needs it and caches no Secrets, so no other Secret
enters its memory; `--enable-secret-cache` turns on a cache of every Secret it may list. It logs no
API key, property value, request URL or body, and puts none in conditions or events; a refused
change names the error type and the refused properties, never the server's description, which may
quote a value.

Do not change `--server-url` or a key on its own to move to another server: the provider would send
one server's key to the other. Follow
[Move the provider to another server](docs/move-server.md).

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
