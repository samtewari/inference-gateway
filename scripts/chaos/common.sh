#!/usr/bin/env bash
set -euo pipefail

run_chaos_scenario() {
  local scenario="$1"
  shift

  local target_url="${TARGET_URL:-http://127.0.0.1:8080/v1/chat/completions}"
  local rps="${RPS:-10}"
  local duration="${DURATION:-30s}"
  local warmup="${WARMUP:-3s}"
  local runs="${RUNS:-5}"
  local seed="${SEED:-1}"
  local kill_delay="${KILL_DELAY:-8}"
  local kills="${KILLS:-1}"
  local kill_interval="${KILL_INTERVAL:-5}"
  local overlay="${OVERLAY:-kind}"
  local out_dir="${OUT_DIR:-docs/benchmarks/chaos-$(date -u +%Y%m%dT%H%M%SZ)-${scenario}}"
  local dry_run=0

  while [ "$#" -gt 0 ]; do
    case "$1" in
      --dry-run) dry_run=1 ;;
      --overlay) overlay="$2"; shift ;;
      --runs) runs="$2"; shift ;;
      --seed) seed="$2"; shift ;;
      --kills) kills="$2"; shift ;;
      --kill-interval) kill_interval="$2"; shift ;;
      --rps) rps="$2"; shift ;;
      --duration) duration="$2"; shift ;;
      --warmup) warmup="$2"; shift ;;
      --out-dir) out_dir="$2"; shift ;;
      --url) target_url="$2"; shift ;;
      *) echo "unknown flag: $1" >&2; exit 2 ;;
    esac
    shift
  done

  local overlay_dir="deploy/k8s/overlays/${overlay}"
  if [ ! -d "${overlay_dir}" ]; then
    echo "unknown overlay: ${overlay} (${overlay_dir} not found)" >&2
    exit 2
  fi

  if [ "${dry_run}" -eq 1 ]; then
    echo "dry-run scenario=${scenario} overlay=${overlay} overlay_dir=${overlay_dir} runs=${runs} seed=${seed} kills=${kills} kill_interval=${kill_interval} rps=${rps} duration=${duration} warmup=${warmup} out_dir=${out_dir} url=${target_url}"
    return 0
  fi

  for cmd in docker kind kubectl python3; do
    if ! command -v "${cmd}" >/dev/null 2>&1; then
      echo "${cmd} is required but not installed" >&2
      exit 1
    fi
  done

  if ! docker info >/dev/null 2>&1; then
    echo "Docker daemon is not reachable" >&2
    exit 1
  fi

  if ! kubectl get deployment inference-gateway >/dev/null 2>&1; then
    echo "inference-gateway deployment not found in current kubectl context" >&2
    exit 1
  fi

  kubectl delete service fakebackend --ignore-not-found >/dev/null
  kubectl apply -k "${overlay_dir}" >/dev/null
  kubectl rollout restart deployment/inference-gateway >/dev/null
  kubectl rollout status deployment/fakebackend --timeout=120s >/dev/null
  kubectl rollout status deployment/inference-gateway --timeout=120s >/dev/null

  if [ ! -x bin/loadgen ]; then
    go build -o bin/loadgen ./cmd/loadgen
  fi

  mkdir -p "${out_dir}"
  local gw_replicas fb_replicas config_hash
  gw_replicas="$(kubectl get deployment inference-gateway -o jsonpath='{.spec.replicas}')"
  fb_replicas="$(kubectl get deployment fakebackend -o jsonpath='{.spec.replicas}')"
  config_hash="$(kubectl get configmap inference-gateway-config -o jsonpath='{.data.config\.yaml}' | python3 -c 'import hashlib,sys; print(hashlib.sha256(sys.stdin.buffer.read()).hexdigest())')"

  local run_files=()
  for run_idx in $(seq 1 "${runs}"); do
    local run_seed=$(( seed + run_idx - 1 ))
    local run_base="run-${run_idx}"
    local load_json="${out_dir}/${run_base}.json"
    local run_meta="${out_dir}/${run_base}-chaos.json"
    local events_file="${out_dir}/${run_base}-events.jsonl"
    : > "${events_file}"

    local start_epoch
    start_epoch="$(date +%s)"
    ./bin/loadgen \
      -url "${target_url}" \
      -rps "${rps}" \
      -warmup "${warmup}" \
      -duration "${duration}" \
      -seed "${run_seed}" \
      -target-process gateway \
      -gateway-addr "127.0.0.1:8080" \
      -backend-addrs "fakebackend:9000" \
      -config-hash "${config_hash}" \
      -out-dir "${out_dir}" \
      -name "${run_base}" &
    local load_pid=$!

    sleep "${kill_delay}"
    local event_epoch event_ts
    event_epoch="$(date +%s)"
    event_ts="$(date -u +%Y-%m-%dT%H:%M:%SZ)"
    local offset_s=$(( event_epoch - start_epoch ))

    if [ "${scenario}" = "rolling-restart" ]; then
      kubectl rollout restart deployment/fakebackend >/dev/null
      echo "{\"timestamp\":\"${event_ts}\",\"offset_seconds\":${offset_s},\"action\":\"rollout_restart\",\"target\":\"deployment/fakebackend\"}" >> "${events_file}"
    else
      local selector="app=fakebackend"
      if [ "${scenario}" = "gateway-pod-kill" ]; then
        selector="app=inference-gateway"
      fi
      for kill_idx in $(seq 1 "${kills}"); do
        if [ "${kill_idx}" -gt 1 ]; then
          sleep "${kill_interval}"
        fi
        event_epoch="$(date +%s)"
        event_ts="$(date -u +%Y-%m-%dT%H:%M:%SZ)"
        offset_s=$(( event_epoch - start_epoch ))
        local kill_seed=$(( run_seed + kill_idx - 1 ))
        local pods victim
        pods="$(kubectl get pods -l "${selector}" --field-selector=status.phase=Running -o jsonpath='{.items[*].metadata.name}')"
        victim="$(python3 -c 'import random,sys; ps=sys.argv[2].split(); print(random.Random(int(sys.argv[1])).choice(ps) if ps else "")' "${kill_seed}" "${pods}")"
        if [ -n "${victim}" ]; then
          echo "${event_ts} killing ${victim} (${selector}, kill=${kill_idx}/${kills}, offset=${offset_s}s)"
          kubectl delete pod "${victim}" --wait=false >/dev/null
          echo "{\"timestamp\":\"${event_ts}\",\"offset_seconds\":${offset_s},\"action\":\"delete_pod\",\"target\":\"${victim}\"}" >> "${events_file}"
        fi
      done
    fi

    wait "${load_pid}"
    kubectl rollout status deployment/fakebackend --timeout=120s >/dev/null
    kubectl rollout status deployment/inference-gateway --timeout=120s >/dev/null

    python3 - "${load_json}" "${events_file}" "${run_meta}" "${scenario}" "${overlay}" "${run_seed}" "${gw_replicas}" "${fb_replicas}" "${config_hash}" <<'PY'
import json, sys

load_path, events_path, out_path, scenario, overlay, seed, gw_rep, fb_rep, cfg_hash = sys.argv[1:10]
with open(load_path) as f:
    report = json.load(f)
events = []
with open(events_path) as f:
    for line in f:
        line = line.strip()
        if line:
            events.append(json.loads(line))

ts = report.get("time_series", [])
warmup_s = int(round(report.get("warmup_seconds", 0)))
recoveries = []
for ev in events:
    ev_sec = max(0, int(ev["offset_seconds"]) - warmup_s)
    rec = None
    streak = 0
    for b in ts:
        sec = int(b["second"])
        if sec < ev_sec:
            continue
        sent = int(b["sent"])
        ok = int(b["ok"])
        rate = (ok / sent) if sent > 0 else 1.0
        if rate >= 0.99:
            streak += 1
            if streak == 3:
                rec = sec - ev_sec
                break
        else:
            streak = 0
    recoveries.append(rec)

out = {
    "scenario": scenario,
    "overlay": overlay,
    "seed": int(seed),
    "timestamp": report["timestamp"],
    "topology": {
        **report.get("topology", {}),
        "overlay": overlay,
        "gateway_replicas": int(gw_rep),
        "backend_replicas": int(fb_rep),
        "config_hash": cfg_hash,
    },
    "machine": report.get("machine", {}),
    "events": events,
    "recovery_seconds_per_event": recoveries,
    "recovery_seconds": max([r for r in recoveries if r is not None], default=None),
    "error_rate": report.get("error_rate", 0.0),
    "error_by_status": report.get("error_by_status", {}),
    "achieved_rps": report.get("achieved_rps", 0.0),
    "loadgen_report": load_path,
}
with open(out_path, "w") as f:
    json.dump(out, f, indent=2)
    f.write("\n")
PY
    run_files+=("${run_meta}")
  done

  python3 - "${out_dir}/aggregate.json" "${scenario}" "${overlay}" "${run_files[@]}" <<'PY'
import json, statistics, sys

out_path, scenario, overlay = sys.argv[1], sys.argv[2], sys.argv[3]
files = sys.argv[4:]
runs = []
for p in files:
    with open(p) as f:
        runs.append(json.load(f))

def summarize(vals):
    if not vals:
        return {"mean": None, "min": None, "max": None, "values": []}
    return {
        "mean": statistics.fmean(vals),
        "min": min(vals),
        "max": max(vals),
        "values": vals,
    }

err_rates = [r["error_rate"] for r in runs]
rec_vals = [r["recovery_seconds"] for r in runs if r["recovery_seconds"] is not None]
agg = {
    "scenario": scenario,
    "overlay": overlay,
    "runs": len(runs),
    "error_rate": summarize(err_rates),
    "recovery_seconds": summarize(rec_vals),
    "per_run_files": files,
}
with open(out_path, "w") as f:
    json.dump(agg, f, indent=2)
    f.write("\n")
print(f"wrote aggregate {out_path}")
PY
}
