# The `Setting` resource

How a `Setting` picks an object, compares and writes its properties, and reloads the server. For
installing and configuring the provider, see the [README](../README.md); for manifests, see
[`examples/`](../examples/).

## Object and value

`object` is the type of a settings object in Stalwart's management API, such as `Http` or
`NetworkListener`, and cannot change. `value` is an object of the properties to manage, each exactly
as the management API takes it. Properties it leaves out are not managed and keep their live values.
A property name must not contain `/`, which the server would read as a path into another property:
set a nested key inside its property's object instead. Write integers plainly, within the signed
64-bit range: those keep every digit, so two integers that a floating-point number cannot tell apart
still differ. Kubernetes itself can round a larger integer, or a number written with an exponent,
before the provider sees it.

## Pick one of several objects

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

## Refer to another object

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

## Read a private text from a Secret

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

## Go back to an older provider version

Before you go back to a provider version without `match`, `references`, `secretRefs`, `format`, `placeholder` or names with dots, take write access away
from each `Setting` that uses them, as described below, and make sure that none owes a reload: an
older version ignores them and could send that reload without checking the object.

## Compare, write and reload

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
as long as the management policies let it write (`Update` for a `Setting` with an external name,
`Create` for one with `match` or without an external name). An Observe-only `Setting` never sends a reload. To take write access away,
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

### Avoid overlapping edits

The provider serializes its own writes. When it merges object keys, it rereads the property,
merges the keys from the `Setting` into the value it read, and sends the whole property. If another
writer, such as Stalwart's web administration, changes a key after that read and before the write,
the provider can overwrite the edit even if the `Setting` leaves that key out. In Stalwart v1.4.0,
a singleton read returns no JMAP state token and a singleton update does not enforce `ifInState`.
The write can succeed, and the `Setting` can report `Synced` while a key it leaves out has the old
value.

Use the provider or an external tool as the sole writer for each managed property. Make changes
to a provider-managed property through its `Setting` manifests, including changes to nested keys.
To hand a property over to the web administration, set `spec.managementPolicies: [Observe]` on
every `Setting` that writes the property and follow the write-access checks above before making
the manual edit. Before restoring write access, record any manual edits to keys the provider
manages in the manifests.

If an edit was lost, check the whole stored property in Stalwart and restore the intended keys
through the chosen writer. To restore them through the provider, declare them in the `Setting`. If
you restore them through the web administration, check what the server stores before reloading its
settings.

## Take a change back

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

## While a resource is being created

Do not change a new `Setting`'s spec while it is still being created: wait until it has its
external name. Crossplane can report a change made in that moment as `Synced` for the new
generation one reconcile before the provider has applied it, and the checks above would then pass
too early. The next reconcile, which follows at once, corrects the status.

## Several resources for one object

Several `Setting`s may manage different properties of one object, or different keys of one
property. One provider instance, which leader election ensures, writes one `Setting` at a time,
so they never undo each other's change, as long as `Setting`s that share a property agree on its
`@type` and on each `@type` nested inside it.
A `Setting` that sets another `@type` replaces the whole value at that level, the property or the
nested object, the other `Setting`'s keys in it included, so give a variant and the keys that
depend on it to one `Setting`. An array is always written whole, with everything inside it, so
give each array to one `Setting` too, and each expression's `match` object and each set: they are
written whole, so two `Setting`s that each set some branches or members undo each other. For edits
outside the provider, see [Avoid overlapping edits](#avoid-overlapping-edits).

## Keep secrets out of a value

**Never put a secret in `value`.** It is stored in plain text in the resource. Stalwart takes a
secret property as a reference instead, such as
`{"@type": "EnvironmentVariable", "variableName": "NAME"}` or a `File` reference, which the server
resolves itself.

## Observe without writing

Every server has every singleton, so nothing is created: `Create` sets the properties that differ
and records the external name; adopting a singleton that already has the spec's values writes
nothing. To only observe one, with `spec.managementPolicies: [Observe]`, set its
`crossplane.io/external-name` annotation yourself, to the object type. Without it, the provider
reads the live values but reports that the object does not exist. When the policies allow `Update` but
not `Create`, the annotation is required: without it nothing is written, and the `Setting` shows an
error that says so. The provider always enforces
management policies and has no flag to turn them off: without them, Crossplane would write even for
an Observe-only `Setting`.

## External names

A `Setting`'s external name (`crossplane.io/external-name`) is its object type. `Create` records it;
an annotation with any other value is an error. The provider finds the object by the spec, never by
the annotation.
