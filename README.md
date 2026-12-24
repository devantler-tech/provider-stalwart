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

The provider is ready when the second command shows `INSTALLED` and `HEALTHY` as `True` and its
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

### Setting

`object` is the type of a settings object in Stalwart's management API, such as `Http` or
`NetworkListener`, and cannot change. `value` is an object of the properties to manage, each exactly
as the management API takes it. Properties it leaves out are not managed and keep their live values.
A property name must not contain `/`, which the server would read as a path into another property:
set a nested key inside its property's object instead. Write integers plainly, within the signed
64-bit range: those keep every digit, so two integers that a floating-point number cannot tell apart
still differ. Kubernetes itself can round a larger integer, or a number written with an exponent,
before the provider sees it.

A type such as `NetworkListener` has several objects. `match` picks one: the object whose properties
have exactly the texts `match` gives. Pick properties that identify it, such as
`{"name": "imaps"}`, and let no other `Setting` manage those properties: changing one would make this
`Setting` lose its object or pick another. The provider looks for the object on every reconcile and never records the ID
the server gave it, so a rebuilt server needs no change to the `Setting`.

Where only a property inside another one identifies the object, write its name with dots. This
picks the certificate the server reads from that file:

```yaml
forProvider:
  object: Certificate
  match:
    certificate.@type: File
    certificate.filePath: /etc/tls/tls.crt
  value: {}
```

Such a name cannot look inside an expression's branches, a set or an account's aliases, which are compared whole. If
`value` also gives `certificate` an `@type`, name the same one in `match`: a live object of another
`@type` is replaced whole. The provider refuses a `value` that drops or changes a property `match`
names.

- If no object matches, the resource does not exist: `Create` makes it from `match` and `value`
  merged together, and an Observe-only `Setting` reports it as missing.
- Changing an object that already exists takes `Update`. A `Setting` that may only create reports an
  error when the object differs, and writes and reloads nothing, not even a reload it owes. To
  settle that, allow `Update` or correct the object in Stalwart.
- `match` cannot change, so a `Setting` never leaves one object half done for another. Make a new
  `Setting` instead.
- If several match, or the objects cannot be read, the `Setting` reports an error, and writes and
  reloads nothing. A reload it owes is sent once it finds its object again.
- A `value` that changes a property `match` names is refused, since the object would stop matching.
- The provider refuses a type with more than 200 objects, rather than miss one, and creates none in
  a type that has 100 or more.
- If a request to create an object fails on the way, the server may still finish it after the
  provider has looked again and created another. Where the server does not itself keep the
  properties in `match` unique, both then match, and the `Setting` reports it: delete one in
  Stalwart, and then reload the server's settings.

Leave `match` out for a singleton, which every server has.

Some properties hold the ID the server gave another object, which Git cannot know. `references` fills
them. Each entry names the `property`, and the `object` type and `match` of the object whose ID it
holds:

```yaml
forProvider:
  object: SystemSettings
  value: {}
  references:
    - property: defaultDomainId
      object: Domain
      match:
        name: example.com
```

The provider looks the ID up on every reconcile. If no object or several match, the `Setting` reports
an error, and writes and reloads nothing. A property must be at the top level of the object, and
cannot be in both `value` and `references` unless the reference has a `placeholder`. Each reference
adds two requests to every read.

With `placeholder`, the ID goes inside a longer text. The property stays in `value`, and each place
the placeholder appears in its texts gets the ID:

```yaml
forProvider:
  object: Http
  value:
    allowedEndpoints:
      match:
        "0":
          if: starts_with(path, '/jmap/upload/') && path != '/jmap/upload/ACCOUNT_ID/'
          then: "403"
      else: "200"
  references:
    - property: allowedEndpoints
      placeholder: ACCOUNT_ID
      object: Account
      match:
        name: alice
```

A placeholder is capital letters, digits and underscores. Choose one that appears nowhere else in the
property. If it does not appear at all, the `Setting` reports an error and writes nothing, unless the
property is an empty object or array, such as the aliases of an account that has none.

While a reference cannot be resolved, the `Setting` corrects none of its other properties either. To
change one before the reference works again, take the entry out of `references`. If it has a
`placeholder`, take its property out of `value`, or its entry out of `secretRefs`, in the same change:
without the reference, the placeholder is ordinary text, and the provider would write it to the server
as it is. The server
keeps its last value for a property the spec leaves out.

A property can also hold a private text that Stalwart takes only as it is, such as the user name of an
outbound relay. `secretRefs` fills it from a Secret in the `Setting`'s own namespace:

```yaml
forProvider:
  object: MtaRoute
  match:
    name: relay
  value:
    authSecret:
      "@type": EnvironmentVariable
      variableName: RELAY_PASSWORD
  secretRefs:
    - property: authUsername
      name: relay-login
      key: username
```

The provider reads the Secret on every reconcile, so a new text is written at the next poll. If the
Secret or key is missing, or the text is empty, the `Setting` reports an error, and writes and reloads
nothing. The property must be at the top level of the object, not in `value`, and in `references` only
with a `placeholder`. Properties from the same Secret always come from one version of it.

With `format: JSON`, the property gets the object or array the text holds. A reference with a
`placeholder` can put an ID in it. This fills an account's aliases from a Secret that holds
`{"0": {"name": "sales", "domainId": "MAIL_DOMAIN", "enable": true, "description": null}}`:

```yaml
forProvider:
  object: Account
  match:
    name: hello
  value: {}
  secretRefs:
    - property: aliases
      name: account
      key: aliases
      format: JSON
  references:
    - property: aliases
      placeholder: MAIL_DOMAIN
      object: Domain
      match:
        name: example.com
```

The text is used whole, a line break at its end included, and never shows in the status, events or
logs. Do not use this for a password or key: Stalwart hides those when they are read, so the property
would always differ. It takes them from an environment variable or file instead, as above.

Whoever can write such a `Setting` can make the provider send any Secret text of that namespace to the
Stalwart server, and see whether it equals a stored value, even without the right to read the Secret.
So let only those who may use every Secret in a namespace write `Setting`s there. Whoever can change
the Secret changes the property too, so let only those who may set that property write the Secret.

Before you go back to a provider version without `match`, `references`, `secretRefs`, `format`, `placeholder` or names with dots, take write access away
from each `Setting` that uses them, as described below, and make sure that none owes a reload: an
older version ignores them and could send that reload without checking the object.

A property is compared with its live value at every level of the objects the spec sets: an object
in the spec matches when every key it sets matches, and a key the server leaves out matches only
`null`. A change sends only the properties that differ. An object of the same `@type` as the live
one is merged onto it, so the keys the spec leaves out keep their live values; an object of another
`@type`, which picks another variant, replaces the live value. An array is compared and replaced
whole: it matches only when each item equals the live item, keys included, and a change sends the
spec's array as it is, so keys an item leaves out do not keep their live values. An expression's
branches, the object under `match`, are compared and replaced whole in the same way: its keys are
the branches themselves, so a branch the server has and the spec does not is a difference, and a
change sends exactly the spec's branches. So is a set, which the management API writes as an
object with the value `true` for each member, such as `{"10.0.0.1": true}`: a member the server
has and the spec does not is a difference, and `{}` says the set must be empty. An account's `aliases`,
an object keyed by number, are compared and replaced whole too: a write removes every alias the spec
does not name, so let one `Setting` name them all. So a `Setting` that
manages a set must name every member: a write removes the others. The provider knows these sets by
name: `acceptedAudiences`, `bind`, `defaultAdminRoleIds`, `defaultUserRoleIds`,
`disabledPermissions`, `enabledPermissions`, `events`, `grantTypes`, `key`, `mxHosts`,
`oauthScopes`, `overrideProxyTrustedNetworks`, `postLogoutRedirectUris`, `proxyTrustedNetworks`,
`redirectUris`, `requireScopes`, `roleIds`, `scopes` and `urlPrefix`. Any other set is compared and
merged by the members the spec names, like an object. After a change
the provider asks the server to reload its settings (`ReloadSettings`), as Stalwart's
documentation says an apply should end. Until a reload succeeds,
`status.atProvider.reloadPending` is `true` and the `Setting` is not up to date, so the provider
keeps trying to reload, even once the stored values match the spec,
as long as the management policies let it write (`Update`, or for a `Setting` with `match` or
without an external name also `Create`). An Observe-only `Setting` never sends a reload. To take write access away,
change the policies first, wait until the `Synced` condition's `observedGeneration` equals the
`Setting`'s `metadata.generation`, and only then check `reloadPending`. The provider never
reconciles one `Setting` twice at once, so by then no reconcile that could still write is running.
If it is `true`, give write access back until it clears.
It saves that mark to the status before it writes, so not even a crash loses it. A reload still
owed is sent after the `Setting`'s next change, so once a revert in Git is written, the `Setting`'s
reload never serves the change you reverted. A revert means setting the property back to the value
the server should hold: removing it from `value` writes nothing, so the owed reload activates the
stored change. If the spec never set that property before, write its old value explicitly. When
the server refuses the change, or a singleton without `references` cannot be read or compared, the owed reload is sent at
once, so neither can hold it up; that reload activates what the server stores, a change you have
reverted included. A change the server refuses, naming why, stores nothing, so it does not make
the provider reload. Any other error may come after the server stored the change, since Stalwart
writes a setting before it clears its caches, so it keeps the reload owed. When the server finished
answering, with an error or with an answer the provider cannot read, the provider sends that reload
at once; when the request failed on the way, the server may still be writing, so the reload waits
for the next reconcile. The provider
writes and reloads one `Setting` at a time, so two of its reloads overlap only when it abandons one
the server may still be running: the client gives up after 30 seconds, and a provider pod that
stops, in a rollout, a restart or an eviction, drops the reload it was waiting for. Stalwart does
not order reloads (each reads the stored settings, then activates what it built), so if that
reload finishes after the provider's next one, its older settings stay active with no mark left,
and no lease or lock in the provider can stop it. A write it abandons the same way can land after
a later reload: the provider keeps the mark and leaves the reload for a later reconcile, but if
that reconcile finds the stored settings already matching the spec, it reloads and clears the mark
before the write lands. The write then waits, stored but not active, until the provider sees the
drift at a later reconcile and writes the spec again. That needs drift in a value the spec still
sets: a property removed from the spec, or a key the spec never set that the late write put back,
is not compared, so nothing repairs it.
Any reload before that, such as one made in the web administration, activates it. The
provider may also send a reload twice: when it stops after the server reloaded but before it
saved that, its next start finds the mark and reloads again, which activates whatever another
writer has stored in between. When a
`Setting` reports that the server's settings cannot
be reloaded, that a request to the server failed, or the provider pod has stopped while it may have
been writing, check the stored settings in the web administration, and reload them yourself once
the server has settled.

A reload activates every setting the server stores, whoever sends it. While a `Setting` still owes
a reload, a reload for another `Setting`, or one from the web administration, therefore also
activates that `Setting`'s stored change, even one you have since reverted in Git, until that
`Setting` is reconciled. To withdraw such a change at once, set the property back to its old value
in a `Setting` whose management policies let it write, and wait until the withdrawal is done before
you change another one: its `Synced` condition is `True` with an `observedGeneration` equal to the
new `metadata.generation`, `status.atProvider.differs` is empty and no reload is pending. An
Observe-only `Setting` reports `Synced` without writing the old value back. If the spec already
holds the old value, nothing changes its generation and the status may predate another writer's
change. The status cannot show that it is fresh, and waiting proves nothing while the provider is
stopped or failing, so check the value in Stalwart itself before you go on. Nor can
these checks show an older reload that finished late, as described above: if a request failed or
the provider pod stopped during the withdrawal, reload the settings yourself once the server has
settled. The provider reloads only after it writes, so these checks also pass when another
writer had already stored the old value without reloading: the provider then writes nothing and
the change you withdrew stays active. Unless you know the provider wrote the value, reload the
server's settings yourself.
`status.atProvider.differs` lists the names of the properties that differ, never their values.

Do not change a new `Setting`'s spec while it is still being created: wait until it has its
external name. Crossplane can report a change made in that moment as `Synced` for the new
generation one reconcile before the provider has applied it, and the checks above would then pass
too early. The next reconcile, which follows at once, corrects the status.

Several `Setting`s may manage different properties of one object, or different keys of one
property. One provider instance, which leader election ensures, writes one `Setting` at a time,
so they never undo each other's change, as long as `Setting`s that share a property agree on its
`@type` and on each `@type` nested inside it.
A `Setting` that sets another `@type` replaces the whole value at that level, the property or the
nested object, the other `Setting`'s keys in it included, so give a variant and the keys that
depend on it to one `Setting`. An array is always written whole, with everything inside it, so
give each array to one `Setting` too, and each expression's `match` object and each set: they are
written whole, so two `Setting`s that each set some branches or members undo each other. The
provider cannot hold off other writers, such as the web administration: a change another writer makes to an unmanaged key of a managed
property, between the provider's read and its write, can be lost.

**Never put a secret in `value`.** It is stored in plain text in the resource. Stalwart takes a
secret property as a reference instead, such as
`{"@type": "EnvironmentVariable", "variableName": "NAME"}` or a `File` reference, which the server
resolves itself.

Every server has every singleton, so nothing is created: `Create` sets the properties that differ
and records the external name; adopting a singleton that already has the spec's values writes
nothing. To only observe one, with `spec.managementPolicies: [Observe]`, set its
`crossplane.io/external-name` annotation yourself, to the object type. Without it, the provider
reads the live values but reports that the object does not exist. The provider always enforces
management policies and has no flag to turn them off: without them, Crossplane would write even for
an Observe-only `Setting`.

### External names

A `Setting`'s external name (`crossplane.io/external-name`) is its object type. `Create` records it;
an annotation with any other value is an error. The provider finds the object by the spec, never by
the annotation.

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
Stalwart itself, as for a withdrawal. As there, the checks also pass when another writer
stored the default without reloading, so unless you know the provider wrote it, reload the
server's settings yourself before you make the `Setting` Observe-only or delete it.

The provider forgets a reload it still owes when its `Setting` is deleted. Before you delete a
`Setting`, take its write access away as described above: make it Observe-only, wait until the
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

The server URL is a flag of the provider, and each API key is in a Secret that a `ProviderConfig`
or `ClusterProviderConfig` names. Every config sends its key to that one URL, so the URL and the
keys change separately. While only some of them have changed, the provider sends one server's key
to the other, even just to observe. A key sent to a server that should not hold it stays sent:
revoke it on its own server. To move the provider to another server, or back, stop it while they
all change:

1. Set `replicas: 0` in the `deploymentTemplate` of the provider's `DeploymentRuntimeConfig`.
   Crossplane keeps a replica count the runtime config sets, so no pod starts again, and without a
   pod nothing reads the key. If Flux or another controller applies the runtime config, make the
   change in its source, or suspend it first, so it cannot restore the replicas or the URL before
   step 4. Wait until Crossplane has applied it and no pod is left. The provider's Deployment, in
   Crossplane's namespace, is named after the provider's current revision:

   ```sh
   rev=$(kubectl get providers.pkg.crossplane.io <the Provider's name> \
     -o jsonpath='{.status.currentRevision}')
   cols=WANT:.spec.replicas,GEN:.metadata.generation
   cols=$cols,SEEN:.status.observedGeneration,PODS:.status.replicas
   kubectl -n crossplane-system get deployment "$rev" -o custom-columns="$cols"
   kubectl get providerrevisions.pkg.crossplane.io \
     -l pkg.crossplane.io/package=<the Provider's name>
   kubectl get pods -A -l pkg.crossplane.io/provider=<the Provider's name>
   ```

   Wait until `WANT` is `0`, `SEEN` equals `GEN`, `PODS` is `<none>`, every revision but `$rev`
   is `Inactive`, and the last command lists no pod. Also check, with
   `kubectl -n crossplane-system get deployments`, that no Deployment is left that is named after
   another revision: until Crossplane has deleted it, it can still start a pod. Crossplane deletes
   the Deployment of an inactive revision, and the pods of every revision carry the label the last
   command selects: Crossplane v2.0 to v2.5 do both. On a later release, check that its provider pods still carry
   `pkg.crossplane.io/provider` with the `Provider`'s name before you rely on that command.
   These checks see only pods and Deployments. A provider started outside the cluster, with `make run` or by
   hand, keeps its old URL and reads the replaced Secrets too: stop every such process and wait
   for it to exit before you go on.

2. Make sure the old server owes no reload. A mark does not say which server it is owed by, so
   after the move the provider would reload only the new one. With no pod left, nothing changes
   the marks, so this list is final:

   ```sh
   cols=NAMESPACE:.metadata.namespace,NAME:.metadata.name
   kubectl get settings.stalwart.m.crossplane.io -A \
     -o custom-columns="$cols,PENDING:.status.atProvider.reloadPending"
   ```

   If any `Setting` shows `true`, the provider may have stored a change on the old server that is
   not active yet. The mark is saved before the write, so it does not prove the write happened,
   and a reload activates everything the old server stores, changes from its web administration
   included. If the old server will keep serving, check in its web administration that what it
   stores is what it should serve, then reload its settings yourself before you go on.
   Do the same, whatever the marks show, if a request to the old server may still have been
   running when the provider stopped: a write that lands late leaves no mark, as described under
   [Use](#use).

3. First suspend whatever else writes the configs or their key Secrets, such as a Flux
   `Kustomization` or a Secret operator, until step 4's checks pass, and point its source at the new
   keys before you resume it. The provider cannot tell an old server's key from a new one's, so a
   reference or a value changed back sends an old key to the new server. Change the URL, and the
   key in every Secret that a config names. Delete a config that has no
   key for the new server, together with the `Setting`s that use it, with
   `kubectl delete --wait=false`: the stopped provider cannot remove their finalizers yet, so a
   delete that waits never returns. The provider refuses a config that is being deleted
   before it reads the key, so once it starts again no `Setting`, old or new, uses that key.
   These commands list the configs:

   ```sh
   kubectl get clusterproviderconfigs.stalwart.m.crossplane.io
   kubectl get providerconfigs.stalwart.m.crossplane.io -A
   ```

4. Set the replicas back to `1`, then check that the configs and `Setting`s you deleted are gone.
   Deleting a `Setting` never calls the server. If a controller applies the runtime config, its
   source must hold the new URL before the replicas return, whether you suspended it in step 1 or
   left it running: from an old source it restores the old URL, at once or when you resume it,
   and the provider sends the new keys to the old server. Check the URL in the live runtime config
   right before you set the replicas. The provider reloads a server only after it writes to
   it, so if the new server already stores the values your `Setting`s set, nothing activates
   them: before the new server serves, check what it has active, or reload its settings yourself.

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
