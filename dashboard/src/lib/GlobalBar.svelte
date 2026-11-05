<script lang="ts">
    import { onMount, onDestroy } from "svelte";
    import { currentPath, getParam, updateParams } from "./router";
    import {
        timeRange,
        autoRefreshEnabled,
        lastRefreshedAt,
        globalSearchQuery,
        activeFilterCount,
        type TimeRange
    } from "./stores";
    import { liveFallback, fallbackNotice } from "./liveFallback";

    let showAbsolute = false;
    let tick = 0;
    let tickTimer: ReturnType<typeof setInterval>;

    let unsubscribePath: (() => void) | undefined;

    onMount(() => {
        tickTimer = setInterval(() => {
            tick += 1;
        }, 10000);

        // URL -> store
        unsubscribePath = currentPath.subscribe(() => {
            const urlRange = getParam("time_range");

            if (isTimeRange(urlRange) && urlRange !== $timeRange) {
                timeRange.set(urlRange);
            }
        });

        return () => {
            unsubscribePath?.();
            clearInterval(tickTimer);
        };
    });

    function isTimeRange(value: string): value is TimeRange {
        return ["15m", "1h", "6h", "24h", "7d", "all"].includes(value);
    }

    function formatRelative(date: Date): string {
        const seconds = Math.floor(
            (Date.now() - date.getTime()) / 1000
        );

        if (seconds < 60) return `${seconds}s ago`;

        const minutes = Math.floor(seconds / 60);

        if (minutes < 60) return `${minutes}m ago`;

        return `${Math.floor(minutes / 60)}h ago`;
    }

    function formatAbsolute(date: Date): string {
        return date.toLocaleString(undefined, {
            timeZoneName: "short"
        });
    }

    function handleTimeRangeChange() {
        updateParams({
            time_range: $timeRange
        });
    }

    // RFC-010 §27: when the page has dropped from live updates to polling (or stopped), say so.
    $: notice = fallbackNotice($liveFallback);

    $: relativeLabel = tick >= 0 && $lastRefreshedAt
        ? formatRelative($lastRefreshedAt)
        : "Never updated";
</script>

<div class="global-bar">
    <label>
        Time range:
        <select
            bind:value={$timeRange}
            on:change={handleTimeRangeChange}
        >
            <option value="15m">15m</option>
            <option value="1h">1h</option>
            <option value="6h">6h</option>
            <option value="24h">24h</option>
            <option value="7d">7d</option>
            <option value="all">All</option>
            <option value="custom" disabled>Custom (coming soon)</option>
        </select>
    </label>

    <label>
        <input type="checkbox" bind:checked={$autoRefreshEnabled} />
        Auto-refresh
    </label>

    <span
        class="last-updated"
        role="status"
        on:mouseenter={() => showAbsolute = true}
        on:mouseleave={() => showAbsolute = false}
    >
        {#if $lastRefreshedAt}
            {showAbsolute ? formatAbsolute($lastRefreshedAt) : relativeLabel}
        {:else}
            Never updated
        {/if}
    </span>

    <input
        type="text"
        placeholder="Global search..."
        bind:value={$globalSearchQuery}
    />

    {#if $activeFilterCount > 0}
        <span class="filter-badge">
            {$activeFilterCount} filter{$activeFilterCount > 1 ? "s" : ""} active
        </span>
    {/if}
</div>

{#if notice}
    <div class="fallback-notice" class:stopped={$liveFallback.mode === "stopped"} role="alert">{notice}</div>
{/if}

<style>
    .fallback-notice {
        padding: 10px 24px;
        font-size: 13px;
        background: var(--warning-50);
        color: var(--warning-700);
        border-bottom: 1px solid var(--warning-200);
    }
    .fallback-notice.stopped {
        background: var(--error-50);
        color: var(--error-700);
        border-bottom-color: var(--error-200);
    }
    .global-bar {
        display: flex;
        gap: 16px;
        align-items: center;
        flex-wrap: wrap;
        padding: 12px 24px;
        border-bottom: 1px solid var(--border);
        background: var(--surface);
    }
    .global-bar :global(label) {
        display: flex;
        align-items: center;
        gap: 8px;
        font-size: 13px;
        color: var(--text-secondary);
    }
    .global-bar select {
        padding: 7px 10px;
        border: 1px solid var(--border-strong);
        border-radius: var(--radius-sm);
        background: var(--surface);
        color: var(--text);
        font-size: 13px;
    }
    .last-updated {
        font-size: 13px;
        color: var(--text-muted);
        cursor: default;
    }
    .filter-badge {
        background: var(--accent-soft);
        color: var(--accent);
        padding: 4px 10px;
        border-radius: var(--radius-pill);
        font-size: 12px;
        font-weight: 500;
    }
    input[type="text"] {
        padding: 7px 12px;
        border: 1px solid var(--border-strong);
        border-radius: var(--radius-sm);
        font-size: 13px;
        min-width: 220px;
        margin-left: auto;
    }
</style>