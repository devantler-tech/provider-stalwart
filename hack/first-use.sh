#!/usr/bin/env bash
# Follow the README as a new user would, on a cluster that already runs the
# provider: apply the example provider config and both example Settings, wait
# until they are ready, and delete them again.
#
# The examples are applied as they are. Only the placeholder key and the
# provider's --server-url are replaced, so that the provider talks to the tests'
# fake Stalwart, which runs in the same cluster. No mail server is needed and
# nothing leaves the cluster.
#
# Usage: make first-use, after make local-deploy.

set -euo pipefail

: "${KIND:=kind}" "${KUBECTL:=kubectl}" "${KIND_CLUSTER_NAME:=local-dev}"
ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
IMAGE=fake-api:first-use
API_KEY=test-api-key
SERVER_URL=http://fake-api.default.svc:8000

# Never touch another cluster than the disposable one.
kubectl() { command "${KUBECTL}" --context "kind-${KIND_CLUSTER_NAME}" "$@"; }

work="$(mktemp -d)"
show_state() {
	status=$?
	rm -rf "${work}"
	if ((status != 0)); then
		kubectl get settings.stalwart.m.crossplane.io -A -o yaml || true
		kubectl -n crossplane-system get pods || true
		kubectl -n crossplane-system logs -l pkg.crossplane.io/provider=provider-stalwart --tail=50 || true
	fi
}
trap show_state EXIT

echo "==> Starting the fake Stalwart"
(cd "${ROOT}" && CGO_ENABLED=0 GOOS=linux go build -o "${work}/fake-api" ./hack/fake-api)
printf 'FROM scratch\nCOPY fake-api /fake-api\nUSER 65532\nENTRYPOINT ["/fake-api"]\n' >"${work}/Dockerfile"
docker build --quiet --tag "${IMAGE}" "${work}"
"${KIND}" load docker-image "${IMAGE}" --name "${KIND_CLUSTER_NAME}"
# A fake of an earlier run could be an older build.
kubectl -n default delete deployment,service fake-api --ignore-not-found
kubectl -n default create deployment fake-api --image="${IMAGE}" --port=8000
kubectl -n default expose deployment fake-api --port=8000
kubectl -n default rollout status deployment/fake-api --timeout=2m

echo "==> Pointing the provider at it"
kubectl patch deploymentruntimeconfig runtimeconfig-provider-stalwart --type=json --patch "[{
	\"op\": \"replace\",
	\"path\": \"/spec/deploymentTemplate/spec/template/spec/containers/0/args\",
	\"value\": [\"--debug\", \"--server-url=${SERVER_URL}\", \"--allow-http\"]
}]"

echo "==> Configuring the provider with the examples"
kubectl create namespace mail --dry-run=client -o yaml | kubectl apply -f -
sed "s|REPLACE_WITH_STALWART_API_KEY|${API_KEY}|" "${ROOT}/examples/providerconfig/secret.yaml" >"${work}/secret.yaml"
grep -q "api-key: ${API_KEY}" "${work}/secret.yaml"
kubectl apply -f "${work}/secret.yaml"
kubectl apply -f "${ROOT}/examples/providerconfig/clusterproviderconfig.yaml"

echo "==> Creating the example Settings"
examples=("${ROOT}/examples/setting.yaml" "${ROOT}/examples/setting-match.yaml")
for file in "${examples[@]}"; do
	kubectl apply -f "${file}"
done
for file in "${examples[@]}"; do
	kubectl wait -f "${file}" --for=condition=Ready --timeout=5m
	kubectl wait -f "${file}" --for=condition=Synced --timeout=1m
done

echo "==> Deleting them"
for file in "${examples[@]}"; do
	kubectl delete -f "${file}" --timeout=1m
done

echo "The examples work: the provider changed the Http settings and created the listener."
