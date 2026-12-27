#!/usr/bin/env bash
set -euo pipefail

DIR="$(cd "$(dirname "$0")" && pwd)/chaos"
SCENARIO="backend-pod-kill"
ARGS=()

while [ "$#" -gt 0 ]; do
  case "$1" in
    --scenario) SCENARIO="$2"; shift ;;
    *) ARGS+=("$1") ;;
  esac
  shift
done

SCRIPT="${DIR}/${SCENARIO}.sh"
if [ ! -x "${SCRIPT}" ] && [ ! -f "${SCRIPT}" ]; then
  echo "unknown scenario: ${SCENARIO}" >&2
  exit 2
fi

exec bash "${SCRIPT}" "${ARGS[@]}"
