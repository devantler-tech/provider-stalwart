# AGENTS.md — provider-stalwart

Conventions for AI agents working in this repo. This is the **canonical** instructions file (plain
Markdown, read natively by GitHub Copilot, Cursor, Codex, … and by Claude Code via the `CLAUDE.md` →
`@AGENTS.md` shim). The monorepo's root [`AGENTS.md`](https://github.com/devantler-tech/monorepo/blob/main/AGENTS.md)
holds the **shared engineering contract** (PR/commit conventions, trust gate, guardrails, draft-PR
discipline); the rules below are what's **specific to this repo**.

## What this repo is

A native [Crossplane](https://crossplane.io) provider for the settings of a
[Stalwart](https://stalw.art) 1.x mail server. It manages one namespaced kind in the API group
`stalwart.m.crossplane.io`, version `v1alpha1`: `Setting`, the chosen properties of one settings
object, a singleton or the one that `spec.forProvider.match` picks, so a GitOps repository can
declare them instead of a script that applies them when the server starts. It is hand-written Go on
[crossplane-runtime](https://github.com/crossplane/crossplane-runtime) v2, adapted from
`devantler-tech/provider-cloudflare`: no Upjet and no Terraform. It calls Stalwart's JMAP management
API (`POST /jmap`, capability `urn:stalwart:jmap`, methods `x:<Object>/query|get|set`) with a small
client of its own; no Stalwart SDK exists in Go.

## Repository layout

| Path                                     | Contents                                                                                                                                  |
|------------------------------------------|-------------------------------------------------------------------------------------------------------------------------------------------|
| `apis/v1alpha1/*_types.go`               | the kind and the provider configs: fields, validation markers, CEL rules                                                                  |
| `apis/v1alpha1/zz_generated.*.go`        | **generated** deepcopy and managed-resource methods                                                                                       |
| `package/crds/**`                        | **generated** CRDs                                                                                                                        |
| `apis/validation_test.go`                | checks `examples/` and the CRD rules against the generated CRDs, offline; skips `examples/install.yaml`, outside the provider's API group |
| `internal/clients/stalwart`              | the client: one JMAP call, singletons, reload, error sanitizing                                                                           |
| `internal/clients/stalwart/stalwarttest` | an in-memory fake of the management API methods the provider uses, for tests                                                              |
| `internal/controller/reconciler`         | what every controller shares: provider config → client, wiring                                                                            |
| `internal/controller/setting`            | the `Setting` controller                                                                                                                  |
| `internal/controller/controllertest`     | connects controller tests to the fake                                                                                                     |
| `internal/controller/config`             | the `ProviderConfig` and `ClusterProviderConfig` usage controllers                                                                        |
| `cmd/provider`                           | the provider binary                                                                                                                       |
| `examples/**`                            | install, provider configs and a `Setting` (placeholders, no secrets)                                                                      |
| `hack/first-use.sh`, `hack/fake-api`     | tries `examples/` in a kind cluster, against the fake API (CI)                                                                            |
| `hack/validate-examples.sh`              | applies `examples/` to a throwaway cluster with `--dry-run=server` (CI); skips `examples/install.yaml`                                    |
| `cluster/local/runtimeconfig.yaml`       | the runtime configuration, with `--server-url`, that `make local-deploy` uses                                                             |
| `build/`                                 | the `crossplane/build` submodule: make targets for build, lint, test, xpkg                                                                |

The user documentation is `README.md` (install, configure, first use), `docs/settings.md` (how a
`Setting` behaves), `docs/operation.md` (keys, who may use them, deleting and running the provider) and
`docs/move-server.md` (changing the server URL). Where this file says "the README", it means all four:
keep each statement in one of them. The README only sums up the security rules and links to the rest.

## Authentication

A Stalwart API key, the value of one key of a Secret, sent as `Authorization: Bearer`. A namespaced
`ProviderConfig` reads it from a Secret in its own namespace (its `secretRef` has no namespace
field). A `ClusterProviderConfig` names the Secret's namespace and lists, in the required
`spec.allowedNamespaces`, the namespaces whose managed resources may use it. The only credentials
source is `Secret`.

The server URL is the required `--server-url` flag. It reads no environment variable, and no
provider config or managed resource can set it, so whoever can write those cannot send the key to
another host. The flag is a container argument, so whoever can write the provider's
`DeploymentRuntimeConfig` or `Provider` controls where the keys go; the README says to let only
cluster admins write them. `CheckSettings` refuses a URL that is not absolute `https`, or
`http` with the `--allow-http` flag (only for a network path encrypted below HTTP, such as a
cluster network that encrypts pod traffic), or that has user information, a query or a fragment.
The HTTP client refuses redirects, ignores the proxy environment variables (a proxy would see the
key of a plain-`http` request) and has a 30-second timeout; the client never retries, because the
managed reconciler does. `TestCheckSettings`, `TestNewRefusesHTTPUnlessAllowed` and
`TestTheHTTPClientIgnoresProxies` guard it.
The provider reads key Secrets directly, one named Secret per reconcile: `--enable-secret-cache`
defaults to off, so no informer brings other Secrets into its memory.

## Behaviour that must not regress

- **No API key and no property value in status, events, logs or errors.** `status.atProvider.differs`
  and the `Diff` name properties, never their values. Naming them still tells a `Setting`'s author
  whether each value matches the one the spec gives, so writing `Setting`s is a read delegation
  too, even with only `Observe`; the README says so. Client errors never repeat the URL, the key or
  the response body; a method error keeps only its type, and a refused `set` only its type and the
  refused property names, because the server's description may quote a value.
  `TestErrorsNeverQuoteTheServer`, `TestObserveNamesDriftWithoutItsValues` and `TestRefusals` guard
  it. The template's `--enable-changelogs` option is left out on purpose: crossplane-runtime's
  change logger sends the whole `Setting`, its values and the manifest annotation included, to a
  sidecar.
- **An object type can only name an object.** `object` matches `^[A-Z][A-Za-z0-9]{0,63}$` in the CRD
  and again in the client (`CheckObject`) before any request, because it becomes part of the method
  name `x:<Object>/get`. `TestObjectTypesCannotNameAnotherMethod` guards it.
- **An answer is only trusted when it answers this call.** The client requires HTTP 200, at most
  1 MiB, exactly one method response, the call's own tag and method name, the singleton's id and an
  empty `notFound`, and an update counts only when the server confirms it in `updated`.
  `TestAnswersToOtherCallsAreRefused` and `TestGetAndUpdateSingleton` guard it.
- **Namespaces not in `spec.allowedNamespaces` are refused before anything else.** `NewClient`
  (`internal/controller/reconciler/reconciler.go`) checks the allow-list before tracking usage,
  reading the Secret or calling Stalwart. `TestNewClient` and `TestConnectRefusesBeforeAnyCall`
  guard it. A config that is being deleted is refused the same way, at the start of every later
  reconcile, also for a `Setting` that names it afterwards; a reconcile already running keeps its
  client, so deletion is no key revocation. `NewClient` reads the config through the uncached API
  reader (`TestTheConfigIsReadUncached`), so neither check runs on a stale cached copy. A
  `ProviderConfig` is only looked up in the managed resource's own namespace, and its Secret in
  the `ProviderConfig`'s.
  The provider sends whatever value a config names as the bearer token, so a config writer
  chooses which Secret value reaches the server; the README says to grant
  `ProviderConfig` writes only to whoever may use every Secret in the namespace, and
  `ClusterProviderConfig` writes only to cluster admins.
- **The URL and the keys change separately.** `--server-url` is one flag for every config, and each
  key is in the Secret a `ProviderConfig` or `ClusterProviderConfig` names, so a server move that
  changes the URL before every key, or a key before the URL, sends one server's key to the other.
  `docs/move-server.md` says to stop the provider (`replicas: 0` in its
  `DeploymentRuntimeConfig`) while the URL and every config's key change, to delete a config that
  has no key for the new server, and to revoke a key that was sent anyway. Crossplane only
  defaults the replica count when the runtime config leaves it unset, and with no pod nothing reads
  the key. It waits until the Deployment, named after the current
  revision, shows `spec.replicas` 0 with its generation observed and no pod is left: an empty pod
  list alone can be momentary. A provider process outside the cluster (`make run`) is
  no pod, so the README has the operator stop every such process as well. Pausing the `Setting`s
  is no barrier: a fixed wait does not
  bound when the provider sees the annotation, and an old `ReconcilePaused` condition can outlive an
  unpause. While it is stopped, the README has the operator reload the old server for any
  `Setting` still marked (a mark does not say which server it is owed by), after checking that
  what the old server stores is safe to activate (a mark is saved before the write, so it does not
  prove one), and delete configs and `Setting`s with `--wait=false`, since only the running
  provider removes their finalizers.
- **`match` finds an object by its properties, never by ID.** `find` lists the type on every read, so
  the server's ID is never stored. No match is a missing object, made only if the policies allow `Create`; two
  matches, an incomplete list, or a value that would break the match are errors, and nothing is
  written. `match` holds only text: a CEL rule cannot tell that the keys of a free-form object
  changed. It is immutable, or a write to one object could be left waiting for its reload while
  the `Setting` moves on to another. `match_test.go` guards it.
- A reference is resolved to an ID on every read, and an ID is never stored. A reference that picks no
  object, or several, writes nothing. `reference_test.go` guards it.
- **Delete changes nothing in Stalwart, and deletion never waits on it.** A singleton cannot be
  deleted, and deleting a keyed object can lose data. The `Setting` connector leaves `Deletes` false, so a resource being deleted gets a client
  that reports it gone without calling Stalwart, and the finalizer comes off even when the server or
  the key is gone. `TestDeleteWithoutCredentials` and `TestDeleteNeverCallsTheServer` guard it.
- **Only spec-set properties are compared and sent.** An object value is compared by the keys it sets,
  recursively; a key the server leaves out matches only `null`. `set` re-reads the singleton right
  before writing and sends only the properties that differ, each merged onto the live value when it
  is an object of the same `@type`, or whole when the `@type` differs. An array is compared and
  sent whole, so an item's left-out keys are not kept (`TestAnArrayIsComparedAndReplacedWhole`).
  After an update it sends
  `ReloadSettings`, and not when nothing differs and no reload is owed: adopting a singleton that
  already matches writes nothing, while a reload an earlier write still owes is sent even when the
  values match. `TestCreateAdoptsWithoutWritingWhenNothingDiffers`,
  `TestCreateSetsWhatDiffersKeepingUnmanagedKeysAndReloads`, `TestAnotherVariantReplacesTheWholeValue`
  and `TestSubsetAndMerge` guard it.
- **Values are compared as the server stores them.** `desired` refuses a top-level name with `/`,
  which the server reads as a path the comparison cannot follow, before any request. Both sides
  decode with `UseNumber`, and `equal` compares every number exactly as a `big.Rat`, whatever its
  spelling (`exactNumber` refuses an exponent of more than three digits), so a plain integer within
  the signed 64-bit range neither matches a neighbour nor gets rounded when `merge` writes it back.
  Kubernetes can round larger integers and exponent forms before the provider sees them.
  `TestRefusals` and `TestNumbersKeepTheirDigits` guard it.
- **A write is reloaded, however late.** `set` marks `status.atProvider.reloadPending` and saves
  the mark through the Kubernetes API before it sends an update, and writes nothing new when that
  save fails, so the mark survives a crash at any point. A reload already owed then waits for the
  next reconcile too. This is deliberate: the save is only tried when the stored value differs
  from the spec, so a reload there would activate a value the spec no longer wants, such as one
  it withdrew, while waiting only delays the earlier change
  (`TestAnOwedReloadWaitsWhenTheNewMarkCannotBeSaved`). Only a successful `ReloadSettings` clears
  a mark an earlier write left; the mark of an update the server refused, having stored nothing,
  is taken back without one, as described below.
  - While it is set, `Observe` reports the `Setting` out of date (or missing, without an external
    name). When the management policies allow a method that sends the reload, it reads nothing:
    the reconcile has one deadline, and a slow read would leave `set` no time for the reload
    (`TestAnOwedReloadThatCanBeSentSkipsTheRead`). For the same reason `write` cuts its own read
    short by `reloadReserve` while a reload is owed
    (`TestAReadThatStallsLeavesTimeForAnOwedReload`). Otherwise, as for an Observe-only `Setting`,
    it still reads, lists the differing properties and reports a read error. For a `Setting` with an
    external name that method is `Update`: the managed reconciler calls `Create` only for a missing
    resource. For one without, it is `Create` alone, as the reconciler never calls `Update` for a
    missing resource. `Create` also counts with `match`, since it may have made the object: `Observe`
    then reports it missing, and `Create` sends the reload
    (`TestCreateAloneFinishesItsReload`). Without `Update` it changes no object that exists, and if
    that object differs it sends no reload either, which would activate values the spec has
    withdrawn (`TestCreateAloneNeverChangesAnExistingObject`). For the same reason, a `Setting`
    with `match` or `references` keeps its reload owed when its object, or one it refers to, cannot
    be read, when several match, or when one is missing
    (`TestAnUnclearMatchWritesNothing`, `TestAnUnclearReferenceWritesNothing`).
    Only a missing object of the spec's own `match` is made again and then reloaded, if the policies
    allow `Create` (`TestAnObjectThatGoesWhileAReloadIsOwedIsMadeAgain`).
  - After `Create`, the managed reconciler saves the create annotations and, on a conflict, loads
    the newer object and marks it `Synced` at its generation, though `Create` applied the previous
    one. The status the provider saved can then read as up to date for a spec it has not applied,
    until the reconcile the reconciler requeues at once. The provider cannot prevent this in the
    runtime, so the README tells the operator not to change a `Setting` while it is being created.
  - An Observe-only `Setting` never sends a reload it owes, by design: Observe stays read-only. The
    README says to change the policies first, wait until the `Synced` condition's
    `observedGeneration` equals `metadata.generation` (the managed reconciler stamps it on every
    condition it marks, and never runs two reconciles of one object at once), and only then check
    `reloadPending`.
    Deleting a `Setting` takes the same steps first, since the provider forgets a mark on delete.
  - `set` folds an owed reload into the reload after its write, so a change the spec has since
    withdrawn by writing the old value is never activated on its own. Removing the property from
    `value` writes nothing, so the owed reload activates the stored change; the README says to
    write the old value instead. It sends the owed reload at once when the value cannot
    be read or compared, or when the server refuses the update, so neither holds it up; that
    reload activates what the server stores, a withdrawn change included.
  - A reload activates every setting the server stores, so another `Setting`'s reload, or one from
    the web administration, still activates a change a `Setting` owes, even a withdrawn one, until
    that `Setting` is reconciled. The README says so; nothing coordinates pending marks across
    `Setting`s.
  - A refusal (a `SetError` with a type: the server stored nothing) clears the mark of the new
    update; after any other failed update the server may have stored it, so the mark stays. A
    `MethodError` is never a refusal: Stalwart writes the object before it clears its caches
    (`crates/jmap/src/registry/set.rs`), and a failure there is a method error. A complete answer
    the client cannot use (undecodable, another call's, a refusal with no type, unconfirmed, both
    confirmed and refused, confirmed by anything but null or an object, oversized, or a non-200
    status with its body read) is an `AnswerError`
    (`TestAnAnswerThatBothConfirmsAndRefusesIsNotARefusal`,
    `TestAnUpdateIsConfirmedOnlyByNullOrAnObject`); a body cut off on the way and a gateway's 502,
    503 or 504 are not. After a `MethodError` or an `AnswerError`
    the server finished the call, so `failedUpdate` sends the owed reload at once; after a request
    that failed on the way it waits for the next reconcile, as the write may still land.
    `TestOnlyAnErrorThatStoredNothingIsARefusal`, `TestAMethodErrorAfterAStoredWriteStillReloads`,
    `TestRefusalWithoutTypeIsNotASetError` and `TestAnHTTPErrorTheServerFinishedIsAnAnswer` guard
    it.
  - The managed reconciler puts the stored status back after `Create`, so `set` saves a mark it
    cleared itself; a failed save only costs one more reload.

  `TestAFailedReloadStaysPendingUntilAReloadSucceeds`, `TestAPendingReloadIsNotUpToDate`,
  `TestAPendingReloadStillShowsDrift`, `TestARefusedUpdateDoesNotHoldUpAnOwedReload`,
  `TestAnOwedReloadIsNotHeldUpByARefusedValue`, `TestARevertIsNeverActivatedOnItsOwn`,
  `TestTheMarkIsSavedBeforeTheWrite`,
  `TestNothingIsWrittenWhenTheMarkCannotBeSaved`, `TestACreateSavesTheMarkItClears` and
  `TestAPendingReloadReportsAFailedReadWhenItCannotWrite` guard it.
- **Settings never undo each other, and reloads never overlap.** `set` holds one package-wide lock
  from its read to the reload, so two `Setting`s that manage different keys of one property cannot
  write back a stale value, as long as they agree on its `@type` and every nested one (`merge`
  replaces the whole value at the level where a `@type` differs, and an array always, the other
  `Setting`'s keys in it included; the README says so), and two reloads cannot overlap:
  Stalwart builds a reload from the settings it reads when the reload starts, so a slow reload could
  install an older snapshot after a newer one. The one gap is a reload or a write the provider
  abandons while the server still runs it, after the 30-second client timeout or when its pod stops
  (a rollout, a restart, an eviction); Stalwart does not order requests and the lease cannot fence
  one the server already accepted. An abandoned write can land after a later reload that cleared
  the mark, so it stays stored but inactive until the next reconcile sees drift in a managed
  value, and for good when the late write changed only what the spec does not set (a removed
  property, an unmanaged key), as nothing compares that. The README
  says to check and reload by hand after either. The lock is a
  one-slot channel, so a reconcile whose context ends while it waits gives up and sends nothing. It
  is per process: leader election, on by default with the lease released on stop, keeps one
  provider pod active, even during a rollout. It does not cover other writers, such as the web
  administration. `TestConcurrentSettingsKeepEachOthersKeys` and
  `TestSettingsOfDifferentObjectsNeverOverlap` guard it, and both fail without the lock;
  `TestAWaitingWriteGivesUpWhenItsContextEnds` guards the wait.
- **Management policies are always enforced.** `cmd/provider` enables the feature with no flag to
  turn it off: without it the managed reconciler ignores the policies and writes even for an
  Observe-only `Setting`.
- **The annotation says the object is managed.** With `[Observe]` and no external name, `Observe` reads the live values but reports that the object does not exist;
  when the policies allow `Update` but not `Create`, it is an error, because the managed reconciler
  never calls `Update` for a missing object (`TestObserveRefusesWhatNothingWouldEnforce`);
  an external name other than the object type is an error. `TestObserveBeforeCreateReportsTheObjectMissing`
  and `TestRefusals` guard it.

## Stalwart API behaviour the code assumes

Read from Stalwart's source at v1.2.4 (`crates/jmap/src/registry`), not from a specification; each
is mirrored by `stalwarttest`:

- A singleton's id is `singleton`. `x:<Object>/get` with `ids: ["singleton"]` returns it in `list`;
  `x:<Object>/set` with `update: {singleton: {...}}` sets the properties given and leaves the others,
  and reports `updated` or `notUpdated` with a `SetError` (`type`, `properties`, `description`).
- `x:<Object>/query` with `limit` and `calculateTotal` returns the `ids` and `total` of a keyed type,
  and `x:<Object>/get` takes those IDs.
- An update is a JMAP patch: each property it names gets the whole value sent, so a nested object
  sent alone would drop the keys it leaves out. The provider merges onto the live value when the
  `@type`, which picks a variant, is the same, and the fake replaces each property it is sent whole.
- `x:Action/set` with `create: {<id>: {"@type": "ReloadSettings"}}` reloads the
  settings; Stalwart's documentation says a declarative apply ends with it.
- Secret properties take `{"@type": "Value"|"EnvironmentVariable"|"File", ...}`
  (`crates/registry/src/utils/secret.rs`), so a manifest never needs to hold a secret.

## Validate before every PR

```sh
(set -e                  # a subshell that stops at the first check that fails
make submodules          # an ordinary clone lacks the build submodule that every make target needs
test -z "$(git status --porcelain)"  # start clean: commit your work first
make generate            # go generate ./apis/... + go mod tidy; never hand-edit generated output
test -z "$(git status --porcelain)"  # no drift or untracked files, as CI's check-diff
go build ./...           # compiles
go vet ./...
go test ./...            # includes the example and CRD-rule validation
make lint                # golangci-lint, 0 issues
)
```

`make build` additionally assembles the Crossplane package image (xpkg) — it needs Docker and is what CI
publishes on release. `make local-deploy` installs it into Crossplane on a kind cluster and requires
the provider's pod to stay Ready, with no restart, for 30 seconds. Every local build has the same
package reference, so Crossplane may keep the CRDs it installed first: after changing an API, run
`make controlplane.down` before `make local-deploy`. When tags exist but none is reachable from
`HEAD`, the build names the package after a bare commit hash, which its local cache cannot match:
pass a version, as in `make local-deploy VERSION=v0.0.0-dev`. `make first-use` then tries `examples/`
on that cluster against the fake API. Separately,
`hack/validate-examples.sh` dry-runs `examples/` against a disposable cluster; CI runs all three. No test
ever contacts a real Stalwart server.

## Generated artifacts — never hand-edit

`apis/v1alpha1/zz_generated.*.go` and `package/crds/**` are produced by `make generate` (controller-gen
and angryjet, pinned as `tool` dependencies in `go.mod`). Change the API in `apis/v1alpha1/*_types.go`
(field markers, `+kubebuilder:validation:XValidation` rules), then **re-run the generator**.

## Maintenance

The **roadmap of record** is this repo's GitHub Issues (native `Epic` issue types, sub-issue links and
milestones). Triage incoming issues into that structure; use native issue types rather than duplicate
classification labels. Implementing PRs use `Fixes #N`. Shared cross-repo rules and the draft-PR
discipline live in the monorepo root `AGENTS.md`.

Repo-specific watch-list for the daily engineer:

- **Track Stalwart.** When Stalwart ships a release, check the management API's singleton and
  `ReloadSettings` methods and the secret reference shapes; confirm or retire the assumptions above,
  and update `internal/clients/stalwart` and `stalwarttest` together.
- **Dependencies.** crossplane-runtime, crossplane/apis and controller-tools move together; regenerate
  after bumping them and check the CRD diff.
- **CI/CD health.** CI runs lint, `make generate` drift, unit tests, example validation, a local deploy
  and the package build; the release workflow publishes and signs the xpkg at
  `ghcr.io/devantler-tech/provider-stalwart` and copies it unchanged to the Upbound Marketplace.
  Keep both green; root-cause failures.
- **Agent-file freshness.** Keep this `AGENTS.md` in sync with the layout, the validate commands, the
  assumptions and the generated-artifact list. Copilot reads `AGENTS.md` directly — don't let it drift.
