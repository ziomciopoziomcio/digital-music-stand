#!/usr/bin/env python3
"""
Generate 300 DPI PNG and PDF charts from CSV files in test_results/.
All chart labels are formatted in Polish for technical documentation.
"""

import argparse
import csv
import os
from collections import defaultdict

import matplotlib
matplotlib.use("Agg")
import matplotlib.pyplot as plt
import numpy as np


def configure_style():
    plt.rcParams.update({
        "figure.dpi": 300,
        "savefig.dpi": 300,
        "font.size": 10,
        "axes.titlesize": 11,
        "axes.labelsize": 10,
        "xtick.labelsize": 9,
        "ytick.labelsize": 9,
        "legend.fontsize": 8.5,
        "axes.grid": True,
        "grid.alpha": 0.3,
        "grid.linestyle": "--",
    })


def save_fig(fig, out_dir: str, stem: str):
    os.makedirs(out_dir, exist_ok=True)
    fig.tight_layout()
    fig.savefig(os.path.join(out_dir, f"{stem}.png"), dpi=300, bbox_inches="tight")
    fig.savefig(os.path.join(out_dir, f"{stem}.pdf"), dpi=300, bbox_inches="tight")
    plt.close(fig)


def plot_pdf_latency(results_dir: str, charts_dir: str):
    samples_path = os.path.join(results_dir, "pdf_latency_samples.csv")
    summary_path = os.path.join(results_dir, "pdf_latency_summary.csv")
    if not os.path.exists(samples_path):
        print(f"Skipping PDF chart: missing {samples_path}")
        return

    grouped = defaultdict(list)
    with open(samples_path, newline="", encoding="utf-8") as f:
        for row in csv.DictReader(f):
            grouped[(row["fixture"], row["pattern"])].append(float(row["latency_ms"]))

    p95_map = {}
    if os.path.exists(summary_path):
        with open(summary_path, newline="", encoding="utf-8") as f:
            for row in csv.DictReader(f):
                p95_map[(row["fixture"], row["pattern"])] = float(row["p95_ms"])

    order = [
        ("vector_10p", "cold_open", "Wektorowy\n(zimny start)"),
        ("vector_10p", "sequential", "Wektorowy\n(sekwencyjny)"),
        ("vector_10p", "random_jump", "Wektorowy\n(losowy skok)"),
        ("vector_10p", "dual_page_spread", "Wektorowy\n(2 strony)"),
        ("raster_10p", "cold_open", "Rastrowy\n(zimny start)"),
        ("raster_10p", "sequential", "Rastrowy\n(sekwencyjny)"),
        ("raster_10p", "random_jump", "Rastrowy\n(losowy skok)"),
        ("raster_10p", "dual_page_spread", "Rastrowy\n(2 strony)"),
    ]

    data, labels, p95s = [], [], []
    for fx, pat, lbl in order:
        vals = grouped.get((fx, pat))
        if vals:
            data.append(vals)
            labels.append(lbl)
            p95s.append(p95_map.get((fx, pat), float(np.percentile(vals, 95))))

    if not data:
        return

    fig, ax = plt.subplots(figsize=(10.5, 4.8))
    bp = ax.boxplot(data, tick_labels=labels, patch_artist=True, showfliers=True)
    for idx, box in enumerate(bp["boxes"]):
        if idx < 4:
            box.set_facecolor("#bae6fd")
            box.set_edgecolor("#0284c7")
        else:
            box.set_facecolor("#fde68a")
            box.set_edgecolor("#d97706")
    for med in bp["medians"]:
        med.set_color("#0f172a")
        med.set_linewidth(1.6)

    x_pos = np.arange(1, len(p95s) + 1)
    ax.scatter(x_pos, p95s, color="#dc2626", marker="D", s=34, zorder=5, label="Percentyl p95")
    ax.axhline(100.0, color="#dc2626", linestyle="--", linewidth=1.4, label="Limit opóźnienia (100 ms)")

    ax.set_ylabel("Czas rasteryzacji [ms]")
    ax.set_title("Rozkład opóźnień rasteryzacji stron PDF (MuPDF / go-fitz)")
    ax.legend(loc="upper left")
    plt.xticks(rotation=20, ha="right")
    save_fig(fig, charts_dir, "pdf_rasterization_latency")


def plot_livesync_scaling(results_dir: str, charts_dir: str):
    csv_path = os.path.join(results_dir, "livesync_latency.csv")
    if not os.path.exists(csv_path):
        print(f"Skipping LiveSync chart: missing {csv_path}")
        return

    rows = []
    with open(csv_path, newline="", encoding="utf-8") as f:
        for row in csv.DictReader(f):
            rows.append(row)

    if not rows:
        return

    series_meta = [
        ("cloud_grpc", "STATE_UPDATE", "Cloud gRPC — STATE_UPDATE", "#0284c7", "o", "-"),
        ("cloud_grpc", "METRONOME_TICK", "Cloud gRPC — METRONOME_TICK", "#0369a1", "s", "--"),
        ("p2p_grpc", "STATE_UPDATE", "P2P LAN gRPC — STATE_UPDATE", "#16a34a", "^", "-"),
        ("p2p_grpc", "METRONOME_TICK", "P2P LAN gRPC — METRONOME_TICK", "#15803d", "v", "--"),
    ]

    fig, (ax_p95, ax_mean) = plt.subplots(1, 2, figsize=(11.0, 4.4), sharey=False)

    for transport, action, label, color, marker, ls in series_meta:
        pts = sorted(
            [r for r in rows if r["transport"] == transport and r["action"] == action],
            key=lambda r: int(r["followers"]),
        )
        if not pts:
            continue
        xs = [int(r["followers"]) for r in pts]
        p95s = [float(r["p95_ms"]) for r in pts]
        means = [float(r["mean_ms"]) for r in pts]
        ax_p95.plot(xs, p95s, label=label, color=color, marker=marker, linestyle=ls, linewidth=1.8)
        ax_mean.plot(xs, means, label=label, color=color, marker=marker, linestyle=ls, linewidth=1.8)

    ax_p95.axhline(100.0, color="#dc2626", linestyle=":", linewidth=1.5, label="Limit opóźnienia (100 ms)")
    ax_p95.set_title("Skalowanie propagacji LiveSync — percentyl p95")
    ax_p95.set_xlabel("Liczba równoczesnych odbiorców (N)")
    ax_p95.set_ylabel("Opóźnienie propagacji p95 [ms]")
    ax_p95.set_xticks([1, 5, 10, 20])
    ax_p95.set_ylim(bottom=0)
    ax_p95.legend(loc="best")

    ax_mean.set_title("Skalowanie propagacji LiveSync — średnia")
    ax_mean.set_xlabel("Liczba równoczesnych odbiorców (N)")
    ax_mean.set_ylabel("Średnie opóźnienie propagacji [ms]")
    ax_mean.set_xticks([1, 5, 10, 20])
    ax_mean.set_ylim(bottom=0)
    ax_mean.legend(loc="best")

    save_fig(fig, charts_dir, "livesync_scaling_latency")


def plot_tuner_accuracy(results_dir: str, charts_dir: str):
    csv_path = os.path.join(results_dir, "tuner_accuracy.csv")
    if not os.path.exists(csv_path):
        print(f"Skipping Tuner chart: missing {csv_path}")
        return

    rows = []
    with open(csv_path, newline="", encoding="utf-8") as f:
        for row in csv.DictReader(f):
            rows.append(row)

    pure = [r for r in rows if r["signal_type"] == "pure_sine"]
    harm = [r for r in rows if r["signal_type"] == "harmonic_noisy"]
    if not pure:
        return

    notes = [f"{r['note']}\n({float(r['true_hz']):.0f} Hz)" for r in pure]
    pure_err = [float(r["cents_err"]) for r in pure]
    harm_err = [float(r["cents_err"]) for r in harm] if len(harm) == len(pure) else None

    x = np.arange(len(notes))
    width = 0.36

    fig, ax = plt.subplots(figsize=(10.5, 4.6))
    ax.axhspan(-5.0, 5.0, color="#bbf7d0", alpha=0.55, label="Strefa stroju (±5 centów)")
    ax.axhline(5.0, color="#16a34a", linestyle="--", linewidth=1.0)
    ax.axhline(-5.0, color="#16a34a", linestyle="--", linewidth=1.0)
    ax.axhline(0.0, color="#475569", linewidth=0.8)

    if harm_err is not None:
        ax.bar(x - width / 2, pure_err, width, label="Czysta sinusoida", color="#0284c7")
        ax.bar(x + width / 2, harm_err, width, label="Harmoniczne + szum (σ=0.02)", color="#f59e0b")
    else:
        ax.bar(x, pure_err, width * 1.5, label="Czysta sinusoida", color="#0284c7")

    ax.set_xticks(x)
    ax.set_xticklabels(notes)
    ax.set_ylabel("Błąd intonacji Δc [centy]")
    ax.set_title("Dokładność tunera chromatycznego (AMDF z całkowitym krokiem opóźnienia)")
    ax.legend(loc="best")
    save_fig(fig, charts_dir, "tuner_cent_error")


def plot_eyetrack_ema_dwell(results_dir: str, charts_dir: str):
    ema_path = os.path.join(results_dir, "eyetrack_ema.csv")
    dwell_path = os.path.join(results_dir, "gaze_dwell_timeline.csv")
    if not os.path.exists(ema_path) and not os.path.exists(dwell_path):
        print("Skipping Eyetrack chart: missing EMA and dwell CSVs")
        return

    fig, axes = plt.subplots(2, 1, figsize=(10.5, 6.8))

    if os.path.exists(ema_path):
        frames, raw_x, ema_x, target_x = [], [], [], []
        with open(ema_path, newline="", encoding="utf-8") as f:
            for row in csv.DictReader(f):
                frames.append(int(row["frame"]))
                raw_x.append(float(row["raw_x"]))
                ema_x.append(float(row["ema_x"]))
                target_x.append(float(row["target_x"]))
        ax = axes[0]
        ax.plot(frames, raw_x, color="#94a3b8", linewidth=1.0, alpha=0.85, label="Sygnał surowy (z szumem)")
        ax.plot(frames, ema_x, color="#0284c7", linewidth=2.0, label="Filtr EMA (α = 0.15)")
        ax.plot(frames, target_x, color="#0f172a", linestyle="--", linewidth=1.1, label="Wartość referencyjna")
        ax.set_ylabel("Znormalizowana pozycja X")
        ax.set_xlabel("Numer klatki")
        ax.set_title("Tłumienie szumu spojrzenia przez filtr wykładniczy EMA (α = 0,15)")
        ax.legend(loc="upper left")

    if os.path.exists(dwell_path):
        t_ms, norm_x, prog, trig_t = [], [], [], []
        with open(dwell_path, newline="", encoding="utf-8") as f:
            for row in csv.DictReader(f):
                ms = float(row["time_ms"]) / 1000.0
                t_ms.append(ms)
                norm_x.append(float(row["norm_x"]))
                prog.append(float(row["progress"]))
                if row["triggered"]:
                    trig_t.append(ms)
        ax2 = axes[1]
        ax2.axhspan(0.0, 0.20, color="#dbeafe", alpha=0.6, label="Strefa PREV (< 0,20)")
        ax2.axhspan(0.80, 1.0, color="#dcfce7", alpha=0.6, label="Strefa NEXT (> 0,80)")
        ax2.plot(t_ms, norm_x, color="#0284c7", linewidth=1.6, label="Znormalizowana oś X spojrzenia")
        ax2.plot(t_ms, prog, color="#d97706", linewidth=1.8, linestyle="-.", label="Postęp czasu skupienia (T_dwell = 3,0 s)")
        for tt in trig_t:
            ax2.axvline(tt, color="#dc2626", linestyle="--", linewidth=1.6, label="Wyzwalacz zmiany strony (cooldown 1,0 s)")
        ax2.set_ylabel("Pozycja / Postęp [0–1]")
        ax2.set_xlabel("Czas [s]")
        ax2.set_title("Maszyna stanów skupienia wzroku (ochrona Midas Touch, cooldown i blokada ekranu)")
        ax2.set_ylim(-0.05, 1.08)
        ax2.legend(loc="center right")

    save_fig(fig, charts_dir, "eyetrack_ema_dwell")


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--results-dir", default="test_results")
    parser.add_argument("--charts-dir", default=os.path.join("test_results", "charts"))
    args = parser.parse_args()

    configure_style()
    plot_pdf_latency(args.results_dir, args.charts_dir)
    plot_livesync_scaling(args.results_dir, args.charts_dir)
    plot_tuner_accuracy(args.results_dir, args.charts_dir)
    plot_eyetrack_ema_dwell(args.results_dir, args.charts_dir)
    print(f"Charts generated in {args.charts_dir}")


if __name__ == "__main__":
    main()
