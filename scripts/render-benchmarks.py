#!/usr/bin/env python3
import glob
import json
import os
import re
import sys


def load_artifacts(root):
    items = []
    for path in sorted(glob.glob(os.path.join(root, "**", "*.json"), recursive=True)):
        try:
            with open(path) as f:
                data = json.load(f)
        except Exception:
            continue
        if "target_rps" not in data or "latency_p50_ms" not in data:
            continue
        items.append((os.path.relpath(path, start="."), data))
    return items


def build_section(items):
    if not items:
        return "no results yet\n"
    lines = [
        "Fake-backend runs measure gateway overhead and resilience behavior rather than real LLM inference performance.",
        "",
        "| Artifact | Topology | Host / Machine | Target / Achieved RPS | Requests (ok / fail / drop) | Error Rate | Latency p50 / p99 (ms) | TTFT p50 / p99 (ms) | Mean Tok/s |",
        "| --- | --- | --- | --- | --- | --- | --- | --- | --- |",
    ]
    for rel, d in items:
        topo = d.get("topology", {})
        proc = topo.get("target_process", "unknown")
        gw = topo.get("gateway_addr", "")
        bks = ",".join(topo.get("backend_addrs", []) or [])
        cfg_hash = topo.get("config_hash", "")
        topo_str = f"`{proc}`"
        if gw:
            topo_str += f" ({gw})"
        if bks:
            topo_str += f" -> {bks}"
        if cfg_hash:
            topo_str += f" cfg:{cfg_hash[:8]}"

        m = d.get("machine", {})
        host = m.get("host_label") or m.get("hostname") or "unknown"
        mach = f"{host} ({m.get('os', '')}/{m.get('arch', '')}, {m.get('num_cpu', '?')} CPU, {m.get('go_version', '')})"

        err_pct = d.get("error_rate", 0.0) * 100.0
        err_map = d.get("error_by_status") or {}
        err_detail = f"{err_pct:.2f}%"
        if err_map:
            parts = [f"{v}x {k}" for k, v in sorted(err_map.items())]
            err_detail += f" ({', '.join(parts)})"

        lines.append(
            f"| [{os.path.basename(rel)}]({rel}) | {topo_str} | {mach} | "
            f"{d.get('target_rps', 0):.2f} / {d.get('achieved_rps', 0):.2f} | "
            f"{d.get('succeeded', 0)} / {d.get('failed', 0)} / {d.get('dropped', 0)} | "
            f"{err_detail} | "
            f"{d.get('latency_p50_ms', 0):.2f} / {d.get('latency_p99_ms', 0):.2f} | "
            f"{d.get('ttft_p50_ms', 0):.2f} / {d.get('ttft_p99_ms', 0):.2f} | "
            f"{d.get('mean_tokens_per_sec', 0):.2f} |"
        )
    return "\n".join(lines) + "\n"


def update_readme(readme_path, section):
    start_tag = "<!-- BENCHMARKS:START -->"
    end_tag = "<!-- BENCHMARKS:END -->"
    if not os.path.exists(readme_path):
        return
    text = open(readme_path).read()
    if start_tag not in text or end_tag not in text:
        return
    replacement = f"{start_tag}\n{section}{end_tag}"
    updated = re.sub(
        re.escape(start_tag) + r".*?" + re.escape(end_tag),
        lambda _: replacement,
        text,
        flags=re.DOTALL,
    )
    with open(readme_path, "w") as f:
        f.write(updated)


def main():
    root = sys.argv[1] if len(sys.argv) > 1 else "docs/benchmarks"
    os.makedirs(root, exist_ok=True)
    items = load_artifacts(root)
    section = build_section(items)
    results_md = os.path.join(root, "RESULTS.md")
    with open(results_md, "w") as f:
        f.write("# Benchmark Results\n\n" + section)
    update_readme("README.md", section)
    print(f"rendered {len(items)} artifact(s) to {results_md}")


if __name__ == "__main__":
    main()
