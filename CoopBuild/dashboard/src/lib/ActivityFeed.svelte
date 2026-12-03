<script lang="ts">
    import { onMount, onDestroy } from "svelte";
    import { autoRefreshEnabled } from "../lib/stores";
    import { fetchSnapshotForLiveHandoff, ApiError } from "../lib/api";
    import { connectLive, type LiveEvent, type LiveState } from "../lib/liveClient";
    import { CATEGORIES, categoryOf, filterEvents, countByCategory, connectionBadge, gapStart, allVisible, showFromHidden, hiddenFromShow, type Category } from "../lib/activity";
    import ActivityGraph from "../lib/ActivityGraph.svelte";
    import DataStateBanner from "../lib/DataStateBanner.svelte";
    import { currentPath, parsePath, updateParams } from "../lib/router";
    import { recordLiveState } from "./telemetry";

    // Height of the List view in px. Overview uses the default; the full-page
    // Live Activity page passes a taller value.
    export let listHeight = 320;

    // RFC-009 §16: put filters + the List/Graph choice in the URL. Defaults to
    // OFF, because this component is embedded twice -- a small summary widget
    // on Overview, and the dedicated Live Activity page. The Overview widget
    // must not fight the rest of that page for ownership of the address bar;
    // only the full-page route opts in.
    export let syncUrl = false;

    const MAX_KEPT = 1000; // events held in memory (feeds the graph and the filters)
    const MAX_LIST = 50; // rows actually rendered
    // Start this many ids behind the snapshot so the feed and graph have history on load.
    // Keep it under the server's replay cap (500, minus the client's 5-id overlap) or the
    // server answers "resync" instead of replaying.
    const PREFILL_IDS = 400;
    const SNAPSHOT_RETRY_MS = 5000;

    let all: LiveEvent[] = []; // newest first
    let liveState: LiveState = "CONNECTING";
    let now = Date.now();
    // Last time ANY bytes arrived from the server (events or keepalive pings).
    let lastConfirmedAt: number | null = null;
    let clock: ReturnType<typeof setInterval> | undefined;

    // Which view is showing. Filters and the live connection are shared by both.
    let view: "list" | "graph" = "list";

    let show: Record<Category, boolean> = allVisible();
    let subject = "";

    // Encode which categories are HIDDEN, not which are shown: an absent
    // param then means "everything visible" (today's actual default), and a
    // category added to CATEGORIES in the future is automatically visible on
    // an old shared link too, instead of silently defaulting to hidden.
    function syncFiltersFromUrl() {
        if (!syncUrl) return;
        const { params } = parsePath($currentPath);
        show = showFromHidden(params.get("hidden"));
        subject = params.get("subject") ?? "";
        view = params.get("view") === "graph" ? "graph" : "list";
    }

    function commitUrl() {
        if (!syncUrl) return;
        updateParams({
            hidden: hiddenFromShow(show),
            subject,
            view: view === "graph" ? "graph" : "", // "list" is the default -- omit it, keep the URL clean
        });
    }

    let stopLive: (() => void) | null = null;
    let unsubscribePath: (() => void) | undefined;
    let retryTimer: ReturnType<typeof setTimeout> | undefined;
    let want = false;
    let starting = false;
    let mounted = false;

    async function start() {
        if (stopLive || starting) return;
        want = true;
        starting = true;
        liveState = "CONNECTING";
        lastConfirmedAt = null;

        try {
            // RFC-010 §16: snapshot first, then connect from its watermark.
            const handoff = await fetchSnapshotForLiveHandoff();
            if (!want) return;

            all = []; // the replay refills it; clearing avoids duplicates on re-enable

            stopLive = connectLive(
                { ...handoff, watermark: Math.max(0, handoff.watermark - PREFILL_IDS) },
                {
                    path: "/live/activity",
                    onEvent: (e) => {
                        // a keyed {#each} crashes on a duplicate key, so never allow one
                        if (all.some((x) => x.id === e.id)) return;
                        all = [e, ...all].slice(0, MAX_KEPT);
                    },
                    onState: (s) => { liveState = s; recordLiveState(s); },
                    onConfirm: (at) => { lastConfirmedAt = at; },
                    onResync: async () => {
                        all = [];
                        return fetchSnapshotForLiveHandoff();
                    },
                },
            );
        } catch (e) {
            if (e instanceof ApiError && (e.status === 401 || e.status === 403)) {
                liveState = "FORBIDDEN";
            } else if (want) {
                liveState = "RECONNECTING";
                retryTimer = setTimeout(start, SNAPSHOT_RETRY_MS);
            }
        } finally {
            starting = false;
        }
    }

    function stop() {
        want = false;
        clearTimeout(retryTimer);
        stopLive?.();
        stopLive = null;
    }

    // The GlobalBar "Auto-refresh" toggle pauses/resumes the live feed too.
    $: if (mounted) {
        if ($autoRefreshEnabled) start();
        else stop();
    }

    onMount(() => {
        syncFiltersFromUrl();
        unsubscribePath = currentPath.subscribe(() => {
            syncFiltersFromUrl(); // no refetch needed, filtered/visible are reactive
        });

        mounted = true;
        clock = setInterval(() => { now = Date.now(); }, 1000); // keeps the graph sliding when quiet
    });
    onDestroy(() => {
        unsubscribePath?.();
        clearInterval(clock);
        stop();
    });

    // Explicit arguments so Svelte re-runs these when any input changes.
    $: filtered = filterEvents(all, show, subject);
    $: visible = filtered.slice(0, MAX_LIST);
    $: counts = countByCategory(all);
    $: anyFilter = subject.trim() !== "" || CATEGORIES.some((c) => !show[c]);

    function clearFilters() {
        show = allVisible();
        subject = "";
        commitUrl();
    }

    $: paused = !$autoRefreshEnabled;
    // RFC-010 §18: the badge says whether the operator is currently seeing updates.
    $: badge = connectionBadge({ paused, state: liveState, lastConfirmedAt, now });
    $: unsure = badge.state === "STALE" || badge.state === "DEGRADED";
    $: gapFrom = gapStart(badge.state, lastConfirmedAt);

    function shortId(id: string): string {
        return id.length > 12 ? `${id.slice(0, 8)}…` : id;
    }
</script>

<div class="header">
    <h4>Live Activity</h4>
    <span class="badge {badge.state.toLowerCase()}">{badge.label}</span>

    <div class="views" role="group" aria-label="View">
        <button class:active={view === "list"} aria-pressed={view === "list"} on:click={() => { view = "list"; commitUrl(); }}>
            List
        </button>
        <button class:active={view === "graph"} aria-pressed={view === "graph"} on:click={() => { view = "graph"; commitUrl(); }}>
            Graph
        </button>
    </div>
</div>

{#if unsure}
    <p class="notice">
        Showing the last confirmed events. New activity may be missing until the connection recovers.
    </p>
{/if}

{#if liveState === "FORBIDDEN" && !paused}
    <DataStateBanner state="FORBIDDEN" />
{:else}
    <div class="filters">
        {#each CATEGORIES as c}
            <button
                class="chip {c}"
                class:off={!show[c]}
                aria-pressed={show[c]}
                on:click={() => { show[c] = !show[c]; commitUrl(); }}
            >
                {c} <span class="n">{counts[c]}</span>
            </button>
        {/each}

        <input type="text" placeholder="Filter by run / subject id" bind:value={subject} on:change={commitUrl} />

        {#if anyFilter}
            <button class="clear" on:click={clearFilters}>Clear filters</button>
        {/if}
    </div>

    {#if view === "graph"}
        <ActivityGraph events={filtered} {now} {gapFrom} />
    {:else}
        <div class="feed" style="max-height: {listHeight}px">
            {#each visible as e (e.id)}
                <div class="item">
                    <span class="time">{new Date(e.at).toLocaleTimeString()}</span>
                    <span class="type {categoryOf(e.type)}">{e.type}</span>
                    <span class="subject" title={e.subject}>{shortId(e.subject)}</span>
                </div>
            {/each}

            {#if all.length === 0}
                <p class="empty">
                    {paused ? "Live feed paused." : liveState === "LIVE" ? "Connected. Waiting for activity…" : "Connecting…"}
                </p>
            {:else if filtered.length === 0}
                <p class="empty">No events match the current filters.</p>
            {/if}
        </div>
    {/if}
{/if}

<style>
    .header { display: flex; align-items: center; gap: 12px; margin: 20px 0 8px; }
    h4 { font-size: 13px; color: var(--text-secondary); margin: 0; }

    .badge { font-size: 11px; font-weight: 500; padding: 2px 8px; border-radius: var(--radius-pill); background: var(--border); color: var(--text-secondary); }
    .badge.live { background: var(--success-50); color: var(--success-700); }
    .badge.reconnecting { background: var(--warning-50); color: var(--warning-700); }
    .badge.forbidden { background: var(--error-50); color: var(--error-700); }
    .badge.paused { background: var(--border); color: var(--text-secondary); }
    .badge.degraded { background: var(--warning-50); color: var(--warning-700); }
    .badge.stale { background: var(--error-50); color: var(--error-700); }
    .badge.resyncing { background: var(--info-50); color: var(--purple-700); }

    .notice { font-size: 12px; color: var(--warning-700); background: var(--warning-50); border: 1px solid var(--warning-200); border-radius: var(--radius-sm); padding: 6px 10px; margin: 0 0 10px; }

    .views { margin-left: auto; display: inline-flex; border: 1px solid var(--border-strong); border-radius: var(--radius-sm); overflow: hidden; }
    .views button { font-size: 12px; padding: 4px 12px; border: none; background: var(--surface); cursor: pointer; color: var(--text-secondary); }
    .views button + button { border-left: 1px solid var(--border-strong); }
    .views button.active { background: var(--info-50); color: var(--info-700); font-weight: bold; }

    .filters { display: flex; gap: 8px; align-items: center; flex-wrap: wrap; margin-bottom: 10px; }
    .chip { font-size: 11px; font-weight: bold; padding: 3px 10px; border-radius: var(--radius-pill); border: 1px solid transparent; cursor: pointer; background: var(--border); color: var(--text-secondary); }
    .chip .n { font-weight: normal; opacity: 0.75; margin-left: 2px; }
    .chip.task { background: var(--info-50); color: var(--info-700); }
    .chip.attempt { background: var(--purple-50); color: var(--purple-700); }
    .chip.schedule { background: var(--warning-50); color: var(--warning-700); }
    .chip.alert { background: var(--error-50); color: var(--error-700); }
    .chip.pii { background: var(--success-50); color: var(--success-700); }
    .chip.system { background: var(--border); color: var(--text); }
    .chip.off { opacity: 0.45; text-decoration: line-through; }
    .filters input { padding: 4px 8px; border: 1px solid var(--border-strong); border-radius: var(--radius-sm); font-size: 12px; min-width: 200px; }
    .clear { font-size: 11px; padding: 3px 10px; border: 1px solid var(--border-strong); border-radius: var(--radius-sm); background: var(--surface); cursor: pointer; }

    .feed { border: 1px solid var(--border); border-radius: var(--radius); overflow-y: auto; }
    .item { display: flex; gap: 12px; align-items: center; padding: 8px 16px; border-top: 1px solid var(--border); font-size: 12px; }
    .item:first-child { border-top: none; }
    .time { color: var(--text-muted); min-width: 76px; }
    .subject { font-family: monospace; color: var(--text-secondary); }
    .empty { padding: 16px; text-align: center; color: var(--text-muted); font-size: 13px; margin: 0; }

    .type { padding: 2px 8px; border-radius: var(--radius-pill); font-size: 11px; font-weight: bold; background: var(--border); }
    .type.task { background: var(--info-50); color: var(--info-700); }
    .type.attempt { background: var(--purple-50); color: var(--purple-700); }
    .type.schedule { background: var(--warning-50); color: var(--warning-700); }
    .type.alert { background: var(--error-50); color: var(--error-700); }
    .type.pii { background: var(--success-50); color: var(--success-700); }
    .type.system { background: var(--border); color: var(--text); }
</style>