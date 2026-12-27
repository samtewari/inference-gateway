#!/usr/bin/env python3
import glob
import json
import os
import re
import statistics
import sys


def summarize(vals):
    return min(vals), statistics.median(vals), max(vals)


def main():
    if len(sys.argv) < 2:
        print("usage: analyze.py <results_dir>", file=sys.stderr)
        sys.exit(2)
    out_dir = sys.argv[1]
    pattern = re.compile(r"^(direct|gateway)-rps([0-9.]+)-rep([0-9]+)\.json$")
    grouped = {}
    for path in sorted(glob.glob(os.path.join(out_dir, "*.json"))):
        name = os.path.basename(path)
        m = pattern.match(name)
        if not m:
            continue
        mode, rps, rep = m.group(1), float(m.group(2)), int(m.group(3))
        with open(path) as f:
            data = json.load(f)
        grouped.setdefault(rps, {}).setdefault(rep, {})[mode] = data

    rps_values = sorted(grouped.keys())
    if not rps_values:
        print(f"no matching overhead JSON files in {out_dir}")
        sys.exit(1)

    rows = []
    baseline_p99 = None
    knee_rps = None
    for rps in rps_values:
        diffs = {
            "p50_ms": [],
            "p99_ms": [],
            "ttft_p50_ms": [],
            "ttft_p99_ms": [],
        }
        gw_p99s = []
        gw_errs = []
        for rep, pair in sorted(grouped[rps].items()):
            if "direct" not in pair or "gateway" not in pair:
                continue
            d, g = pair["direct"], pair["gateway"]
            diffs["p50_ms"].append(g["latency_p50_ms"] - d["latency_p50_ms"])
            diffs["p99_ms"].append(g["latency_p99_ms"] - d["latency_p99_ms"])
            diffs["ttft_p50_ms"].append(g["ttft_p50_ms"] - d["ttft_p50_ms"])
            diffs["ttft_p99_ms"].append(g["ttft_p99_ms"] - d["ttft_p99_ms"])
            gw_p99s.append(g["latency_p99_ms"])
            gw_errs.append(g["error_rate"])
        if not diffs["p99_ms"]:
            continue
        med_p99 = statistics.median(gw_p99s)
        max_err = max(gw_errs)
        if baseline_p99 is None:
            baseline_p99 = med_p99
        if knee_rps is None and baseline_p99 > 0 and (med_p99 > 2.0 * baseline_p99 or max_err > 0.01):
            knee_rps = rps
        rows.append((rps, diffs, med_p99, max_err))

    lines = [
        "# Gateway Overhead Analysis",
        "",
        f"Source directory: `{out_dir}`",
        f"Detected knee RPS: `{knee_rps if knee_rps is not None else 'none'}`",
        "",
        "| RPS | p50 diff (min/med/max ms) | p99 diff (min/med/max ms) | TTFT p50 diff (min/med/max ms) | TTFT p99 diff (min/med/max ms) | GW p99 med (ms) | GW max err |",
        "| --- | --- | --- | --- | --- | --- | --- |",
    ]
    for rps, diffs, med_p99, max_err in rows:
        def fmt(key):
            lo, md, hi = summarize(diffs[key])
            return f"{lo:.2f} / {md:.2f} / {hi:.2f}"
        lines.append(
            f"| {rps:g} | {fmt('p50_ms')} | {fmt('p99_ms')} | {fmt('ttft_p50_ms')} | {fmt('ttft_p99_ms')} | {med_p99:.2f} | {max_err:.4f} |"
        )

    md_path = os.path.join(out_dir, "overhead-summary.md")
    with open(md_path, "w") as f:
        f.write("\n".join(lines) + "\n")
    print(f"wrote {md_path}")

    try:
        import matplotlib
        matplotlib.use("Agg")
        import matplotlib.pyplot as plt
    except ImportError:
        print("matplotlib not installed; skipping PNG chart generation")
        return

    xs = [r[0] for r in rows]
    p50_med = [statistics.median(r[1]["p50_ms"]) for r in rows]
    p99_med = [statistics.median(r[1]["p99_ms"]) for r in rows]
    plt.figure(figsize=(8, 4.5))
    plt.plot(xs, p50_med, marker="o", label="p50 overhead (ms)")
    plt.plot(xs, p99_med, marker="s", label="p99 overhead (ms)")
    if knee_rps is not None:
        plt.axvline(knee_rps, linestyle="--", color="red", label=f"knee ({knee_rps:g} RPS)")
    plt.xlabel("Target RPS")
    plt.ylabel("Gateway - Direct Latency (ms)")
    plt.title("Gateway Latency Overhead vs RPS")
    plt.legend()
    plt.grid(True, alpha=0.3)
    plt.tight_layout()
    chart_path = os.path.join(out_dir, "overhead-latency.png")
    plt.savefig(chart_path)
    plt.close()
    print(f"wrote {chart_path}")


if __name__ == "__main__":
    main()
