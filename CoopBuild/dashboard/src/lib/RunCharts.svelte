<script lang="ts">
    import { onMount, onDestroy } from "svelte";
    import { getRuns, type RunListItem } from "./api";
    import { statusOf } from "./status";
    import { timeRange } from "./stores";
    import { startRefresh } from "./refresh";
    import { runRefreshTick } from "./liveRefreshStores";
    import { createdFromParam, rangeMs, bucketMsFor, bucketLabel } from "./timeRange";
    import { CHART_COLORS, CHART_FONT, baseOptions } from "./chartTheme";
    import ChartCanvas from "./Chart.svelte";
    import DataStateBanner from "./DataStateBanner.svelte";
    import { deriveState, errorMessage } from "./dataState";
    import { showsData } from "./pageState";

    // One fetch feeds all three charts. 200 is well past what any of them need to look right and
    // still one cheap request; the charts are a shape-of-the-data view, not an audit trail.
    const SAMPLE_LIMIT = 200;

    let rows: RunListItem[] = [];
    let error: unknown = null;
    let isFetching = false;
    let hasLoadedOnce = false;
    let hasLoadedSuccessfully = false;
    let stopRefresh: (() => void) | undefined;

    async function load() {
        isFetching = true;
        try {
            const res = await getRuns(`?limit=${SAMPLE_LIMIT}&offset=0${createdFromParam($timeRange)}`);
            rows = res.runs ?? [];
            error = null;
            hasLoadedSuccessfully = true;
        } catch (e) {
            error = e;
        } finally {
            isFetching = false;
            hasLoadedOnce = true;
        }
    }

    onMount(() => {
        load();
        stopRefresh = startRefresh(load, { ticks: [runRefreshTick], gaugeEveryMs: 30000 });
    });

    onDestroy(() => stopRefresh?.());

    $: if ($timeRange) load();

    $: state = deriveState({
        hasLoadedOnce,
        hasLoadedSuccessfully,
        isFetching,
        error,
        isEmpty: false, // an empty window is a real answer ("nothing ran"), not an empty state
    });

    // --- Runs over time ------------------------------------------------------
    // Single series on purpose: this answers "how much ran, when", which is plain magnitude. A
    // stacked by-status version would put green beside red, the one pair a deuteranope cannot
    // separate, and a stack gives no way to put a label on each segment.
    $: timestamps = rows
        .map(r => new Date(r.CreatedAt).getTime())
        .filter(t => Number.isFinite(t) && t > 0)
        .sort((a, b) => a - b);

    $: spanMs = (() => {
        const fromRange = rangeMs($timeRange);
        if (fromRange !== null) return fromRange;
        // "all": span the data itself, with an hour as the floor so a handful of runs
        // seconds apart does not become sixty one-minute buckets.
        if (timestamps.length < 2) return 60 * 60 * 1000;
        return Math.max(timestamps[timestamps.length - 1] - timestamps[0], 60 * 60 * 1000);
    })();

    $: buckets = (() => {
        if (timestamps.length === 0) return [] as { start: number; count: number }[];
        const bucketMs = bucketMsFor(spanMs);
        const end = Math.max(Date.now(), timestamps[timestamps.length - 1]);
        const start = rangeMs($timeRange) !== null ? end - spanMs : timestamps[0];
        const firstEdge = Math.floor(start / bucketMs) * bucketMs;
        const out: { start: number; count: number }[] = [];
        for (let edge = firstEdge; edge <= end; edge += bucketMs) out.push({ start: edge, count: 0 });
        for (const t of timestamps) {
            const i = Math.floor((t - firstEdge) / bucketMs);
            if (i >= 0 && i < out.length) out[i].count += 1;
        }
        return out;
    })();

    $: trendConfig = {
        type: "bar" as const,
        data: {
            labels: buckets.map(b => bucketLabel(b.start, bucketMsFor(spanMs))),
            datasets: [
                {
                    label: "Runs created",
                    data: buckets.map(b => b.count),
                    backgroundColor: CHART_COLORS.blue,
                    hoverBackgroundColor: "#1f5fae",
                    borderRadius: 4,          // rounded data-end, anchored to the baseline
                    borderSkipped: "bottom" as const,
                    maxBarThickness: 28,
                },
            ],
        },
        options: {
            ...baseOptions(),
            plugins: {
                ...baseOptions().plugins,
                tooltip: {
                    ...baseOptions().plugins.tooltip,
                    callbacks: {
                        label: (c: { parsed: { y: number } }) =>
                            `${c.parsed.y} run${c.parsed.y === 1 ? "" : "s"}`,
                    },
                },
            },
        },
    };

    // --- Outcome breakdown ---------------------------------------------------
    // Horizontal bars, so every status carries its own text label on the axis and its count at the
    // end. Colour repeats what the label already says rather than being the only way to read it.
    const OUTCOMES: { key: string; label: string; color: string }[] = [
        { key: "completed", label: "Succeeded", color: CHART_COLORS.good },
        { key: "failed", label: "Failed", color: CHART_COLORS.critical },
        { key: "running", label: "Running", color: CHART_COLORS.blue },
        { key: "queued", label: "Queued", color: CHART_COLORS.violet },
        { key: "blocked", label: "Blocked", color: CHART_COLORS.serious },
    ];

    $: counts = rows.reduce<Record<string, number>>((acc, r) => {
        const k = statusOf(r).toLowerCase();
        acc[k] = (acc[k] ?? 0) + 1;
        return acc;
    }, {});

    $: outcomeConfig = {
        type: "bar" as const,
        data: {
            labels: OUTCOMES.map(o => o.label),
            datasets: [
                {
                    label: "Runs",
                    data: OUTCOMES.map(o => counts[o.key] ?? 0),
                    backgroundColor: OUTCOMES.map(o => o.color),
                    borderRadius: 4,
                    borderSkipped: "start" as const,
                    maxBarThickness: 18,
                },
            ],
        },
        options: {
            ...baseOptions(),
            indexAxis: "y" as const,
            scales: {
                x: {
                    beginAtZero: true,
                    border: { display: false },
                    grid: { color: CHART_COLORS.grid, drawTicks: false },
                    ticks: { color: CHART_COLORS.textMuted, font: { family: CHART_FONT, size: 11 }, precision: 0 },
                },
                y: {
                    grid: { display: false },
                    border: { display: false },
                    ticks: { color: CHART_COLORS.text, font: { family: CHART_FONT, size: 12 } },
                },
            },
            plugins: {
                ...baseOptions().plugins,
                tooltip: {
                    ...baseOptions().plugins.tooltip,
                    callbacks: {
                        label: (c: { parsed: { x: number } }) =>
                            `${c.parsed.x} run${c.parsed.x === 1 ? "" : "s"}`,
                    },
                },
            },
        },
    };

    // --- Success rate --------------------------------------------------------
    // Finished runs only: counting queued or running work as "not succeeded" would read as a
    // failure rate that falls every time something is enqueued.
    $: succeeded = counts["completed"] ?? 0;
    $: failed = counts["failed"] ?? 0;
    $: finished = succeeded + failed;
    $: successRate = finished > 0 ? (succeeded / finished) * 100 : null;

    $: gaugeColor =
        successRate === null ? CHART_COLORS.grid
        : successRate >= 90 ? CHART_COLORS.good
        : successRate >= 70 ? CHART_COLORS.warning
        : CHART_COLORS.critical;

    $: gaugeConfig = {
        type: "doughnut" as const,
        data: {
            labels: ["Succeeded", "Failed"],
            datasets: [
                {
                    data: successRate === null ? [0, 1] : [succeeded, failed],
                    backgroundColor: [gaugeColor, CHART_COLORS.grid],
                    borderWidth: 2,              // the 2px surface gap between segments
                    borderColor: CHART_COLORS.surface,
                    circumference: 180,
                    rotation: 270,
                },
            ],
        },
        options: {
            responsive: true,
            maintainAspectRatio: false,
            cutout: "72%",
            animation: { duration: 300 },
            plugins: {
                legend: { display: false },
                tooltip: { enabled: successRate !== null, ...baseOptions().plugins.tooltip },
            },
        },
    };
</script>

<section class="charts">
    {#if showsData(state)}
        <div class="panel wide">
            <header>
                <h4>Runs over time</h4>
                <p>{rows.length === SAMPLE_LIMIT ? `Most recent ${SAMPLE_LIMIT} runs` : `${rows.length} run${rows.length === 1 ? "" : "s"}`} in the selected range</p>
            </header>
            {#if buckets.length === 0}
                <p class="empty">No runs in this time range.</p>
            {:else}
                <ChartCanvas config={trendConfig} height="100%" label="Bar chart of runs created over time" />
            {/if}
        </div>

        <div class="panel">
            <header>
                <h4>Success rate</h4>
                <p>Of runs that finished</p>
            </header>
            <div class="gauge">
                <ChartCanvas config={gaugeConfig} height={150} label="Share of finished runs that succeeded" />
                <div class="gauge-value">
                    <strong>{successRate === null ? "—" : `${successRate.toFixed(1)}%`}</strong>
                    <span>{finished} finished</span>
                </div>
            </div>
            <!-- No colour key here on purpose: the arc's colour is the rate's band (green/amber/red),
                 not an identity for "succeeded", so a legend dot beside each count would claim a
                 mapping that does not exist. The two counts are given as plain text instead. -->
            <p class="gauge-counts"><strong>{succeeded}</strong> succeeded · <strong>{failed}</strong> failed</p>
        </div>

        <div class="panel">
            <header>
                <h4>Run outcomes</h4>
                <p>Current state of sampled runs</p>
            </header>
            <ChartCanvas config={outcomeConfig} height={190} label="Horizontal bar chart of runs by execution state" />
        </div>
    {:else}
        <div class="panel wide full">
            <DataStateBanner {state} message={errorMessage(error)} />
        </div>
    {/if}
</section>

<style>
    /* One row: the trend gets the width it needs to read as a time series, the two summaries sit
       beside it at equal height. An earlier version had the trend span two stacked panels, which
       stretched the bars to the combined height of both and looked like a different chart. */
    .charts {
        display: grid;
        grid-template-columns: 2fr 1fr 1fr;
        gap: 20px;
        margin-bottom: 28px;
        align-items: stretch;
    }
    .panel {
        padding: 18px;
        background: var(--surface);
        border: 1px solid var(--border);
        border-radius: var(--radius-lg);
        box-shadow: var(--shadow-xs);
    }
    .panel.wide {
        display: flex;
        flex-direction: column;
    }
    .panel.wide :global(.chart-box) {
        flex: 1;
        min-height: 220px;
    }
    .panel.full {
        grid-column: 1 / -1;
    }
    header {
        margin-bottom: 16px;
    }
    header h4 {
        margin: 0 0 2px;
        font-size: 15px;
    }
    header p {
        margin: 0;
        font-size: 12px;
        color: var(--text-muted);
    }
    .gauge {
        position: relative;
    }
    .gauge-value {
        position: absolute;
        left: 0;
        right: 0;
        bottom: 6px;
        text-align: center;
        pointer-events: none;
    }
    .gauge-value strong {
        display: block;
        font-size: 28px;
        font-weight: 600;
        letter-spacing: -0.02em;
        color: var(--text);
    }
    .gauge-value span {
        font-size: 11px;
        color: var(--text-muted);
    }
    .gauge-counts {
        margin: 12px 0 0;
        text-align: center;
        font-size: 12px;
        color: var(--text-secondary);
    }
    .gauge-counts strong {
        color: var(--text);
        font-weight: 600;
    }
    .empty {
        margin: 0;
        padding: 40px 0;
        text-align: center;
        font-size: 13px;
        color: var(--text-muted);
    }

    @media (max-width: 1400px) {
        .charts {
            grid-template-columns: 1fr 1fr;
        }
        .panel.wide {
            grid-column: 1 / -1;
        }
    }

    @media (max-width: 800px) {
        .charts {
            grid-template-columns: 1fr;
        }
    }
</style>
