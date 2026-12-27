#!/usr/bin/env bash
set -euo pipefail

CLUSTER_NAME="${CLUSTER_NAME:-inference-gateway}"
KIND_CONFIG="deploy/kind-config.yaml"
GW_IMAGE="inference-gateway:kind"
FB_IMAGE="inference-gateway-fakebackend:kind"

for cmd in docker kind kubectl; do
  if ! command -v "${cmd}" >/dev/null 2>&1; then
    echo "${cmd} is required but not installed" >&2
    exit 1
  fi
done

if ! docker info >/dev/null 2>&1; then
  echo "Docker daemon is not reachable" >&2
  exit 1
fi

if ! kind get clusters | grep -qx "${CLUSTER_NAME}"; then
  kind create cluster --name "${CLUSTER_NAME}" --config "${KIND_CONFIG}"
fi

docker build --target gateway -t "${GW_IMAGE}" -f deploy/Dockerfile .
docker build --target fakebackend -t "${FB_IMAGE}" -f deploy/Dockerfile .

kind load docker-image --name "${CLUSTER_NAME}" "${GW_IMAGE}"
kind load docker-image --name "${CLUSTER_NAME}" "${FB_IMAGE}"

kubectl apply -f https://github.com/kubernetes-sigs/metrics-server/releases/latest/download/components.yaml
kubectl -n kube-system patch deployment metrics-server --type=json \
  -p='[{"op":"add","path":"/spec/template/spec/containers/0/args/-","value":"--kubelet-insecure-tls"}]'
kubectl -n kube-system rollout status deployment/metrics-server --timeout=120s

kubectl apply -k deploy/k8s/overlays/kind
kubectl rollout status deployment/fakebackend --timeout=120s
kubectl rollout status deployment/inference-gateway --timeout=120s
kubectl get pods,svc
