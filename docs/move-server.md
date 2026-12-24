# Move the provider to another server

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
   [The `Setting` resource](settings.md).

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
