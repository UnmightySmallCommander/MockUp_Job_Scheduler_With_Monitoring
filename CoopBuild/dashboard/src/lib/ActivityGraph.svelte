<script lang="ts">
    import { CATEGORIES, bucketEvents, isGapBucket, type Bucket, type Category } from "../lib/activity";
    import type { LiveEvent } from "./liveClient";

    // Already-filtered events, and the current time. `now` is passed in (the
    // parent ticks it every second) so the chart keeps sliding when it's quiet.
    export let events: LiveEvent[];
    export let now: number;
    // Time (ms) after which the live connection stopped confirming, or null when it is healthy.
    // Buckets from there on are drawn as "no data", never as empty (zero) bars -- RFC-009 §19.
    export let gapFrom: number | null = null;

    const BUCKET_MS = 10_000;
    const BUCKET_COUNT = 30; // 30 x 10s = a 5 minute window

    const W = 600;
    const H = 150;
    const PAD_L = 30;
    const PAD_R = 6;
    const PAD_T = 8;
    const PAD_B = 20;
    const plotW = W - PAD_L - PAD_R;
    const plotH = H - PAD_T - PAD_B;
    const slot = plotW / BUCKET_COUNT;

    const COLORS: Record<Category, string> = {
        task: "#3b82f6",
        attempt: "#8b5cf6",
        schedule: "#f59e0b",
        alert: "#ef4444",
        pii: "#22c55e",
        system: "#64748b",
        other: "#9ca3af",
    };

    $: buckets = bucketEvents(events, now, BUCKET_MS, BUCKET_COUNT);
    // at least 5, so a single event doesn't fill the whole chart height
    $: yMax = Math.max(5, ...buckets.map((b) => b.total));
    $: totalInWindow = buckets.reduce((sum, b) => sum + b.total, 0);
    $: gapCount = buckets.filter((b) => isGapBucket(b.start, gapFrom)).length;

    // Stack the non-empty categories of one bucket from the bottom up.
    function segments(b: Bucket, yMax: number) {
        let stacked = 0;
        return CATEGORIES.filter((c) => b.counts[c] > 0).map((c) => {
            const h = (b.counts[c] / yMax) * plotH;
            const y = PAD_T + plotH - stacked - h;
            stacked += h;
            return { cat: c, y, h };
        });
    }

    function tooltip(b: Bucket, gapFrom: number | null): string {
        const start = new Date(b.start).toLocaleTimeString();
        if (isGapBucket(b.start, gapFrom)) {
            return `${start}: no data -- the live connection has not confirmed since ${new Date(gapFrom as number).toLocaleTimeString()}`;
        }
        const parts = CATEGORIES.filter((c) => b.counts[c] > 0).map((c) => `${c} ${b.counts[c]}`);
        return `${start}: ${b.total} event${b.total === 1 ? "" : "s"}${parts.length ? ` (${parts.join(", ")})` : ""}`;
    }
</script>

<div class="graph">
    <svg
        viewBox="0 0 {W} {H}"
        role="img"
        aria-label="Events per 10 seconds over the last 5 minutes. {totalInWindow} events in the window.{gapCount > 0 ? ` ${gapCount} of ${buckets.length} intervals have no data because the live connection is not confirming.` : ""}"
    >
        <!-- top gridline (= yMax) and baseline -->
        <line x1={PAD_L} x2={W - PAD_R} y1={PAD_T} y2={PAD_T} class="grid" />
        <line x1={PAD_L} x2={W - PAD_R} y1={PAD_T + plotH} y2={PAD_T + plotH} class="axis" />
        <text x={PAD_L - 4} y={PAD_T + 3} text-anchor="end" class="label">{yMax}</text>
        <text x={PAD_L - 4} y={PAD_T + plotH + 3} text-anchor="end" class="label">0</text>

        {#each buckets as b, i (b.start)}
            <g>
                <title>{tooltip(b, gapFrom)}</title>
                <!-- invisible full-height hit area so quiet buckets still show a tooltip -->
                <rect x={PAD_L + i * slot} y={PAD_T} width={slot} height={plotH} fill="transparent" />
                {#if isGapBucket(b.start, gapFrom)}
                    <!-- unknown, not zero: a grey dashed block instead of an empty column -->
                    <rect x={PAD_L + i * slot + 1} y={PAD_T} width={Math.max(1, slot - 2)} height={plotH} class="gap" />
                {/if}
                {#each segments(b, yMax) as s (s.cat)}
                    <rect
                        x={PAD_L + i * slot + 1}
                        y={s.y}
                        width={Math.max(1, slot - 2)}
                        height={s.h}
                        fill={COLORS[s.cat]}
                    />
                {/each}
            </g>
        {/each}

        <text x={PAD_L} y={H - 5} class="label">5 min ago</text>
        <text x={W - PAD_R} y={H - 5} text-anchor="end" class="label">now</text>
    </svg>

    <div class="legend">
        {#each CATEGORIES as c}
            <span class="key"><i style="background:{COLORS[c]}"></i>{c}</span>
        {/each}
        <span class="units">bars = events per 10 s</span>
        {#if gapCount > 0}
            <span class="key"><i class="gapkey"></i>no data (connection not confirming)</span>
        {/if}
        <span class="total">{totalInWindow} event{totalInWindow === 1 ? "" : "s"} in the last 5 min</span>
    </div>
</div>

<style>
    .graph { border: 1px solid var(--border); border-radius: var(--radius); padding: 8px 12px; margin-bottom: 10px; }
    svg { width: 100%; height: auto; display: block; }
    .grid { stroke: var(--border); stroke-dasharray: 3 3; }
    .axis { stroke: var(--border-strong); }
    .label { font-size: 10px; fill: var(--text-muted); }
    .gap { fill: var(--border); stroke: var(--text-muted); stroke-dasharray: 2 2; opacity: 0.85; }
    .units { color: var(--text-muted); }
    .key i.gapkey { background: var(--border); border: 1px dashed var(--text-muted); }
    .legend { display: flex; gap: 14px; align-items: center; font-size: 11px; color: var(--text-secondary); margin-top: 4px; }
    .key { display: inline-flex; align-items: center; gap: 4px; }
    .key i { width: 9px; height: 9px; border-radius: 2px; display: inline-block; }
    .total { margin-left: auto; color: var(--text-muted); }
</style>