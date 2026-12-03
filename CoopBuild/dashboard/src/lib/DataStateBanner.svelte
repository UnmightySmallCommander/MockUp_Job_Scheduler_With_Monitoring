<script lang="ts">
    import { recordBannerShown } from "./telemetry";
    import type { DataState } from "./dataState";

    export let state: DataState;
    export let message: string | null = null;

    // RFC-009 §23: "stale-data banner frequency" / "permission-denied
    // navigation". Tracks the actual TRANSITION into a state, not every
    // re-render while it is showing -- INITIAL_LOADING is excluded since it
    // is expected, ordinary behaviour, not a failure signal.
    let lastRecorded: string | undefined;
    $: if ((state === "EMPTY" || state === "ERROR" || state === "FORBIDDEN") && state !== lastRecorded) {
        recordBannerShown(state);
        lastRecorded = state;
    }
</script>

{#if state === "INITIAL_LOADING"}
    <p class="state-banner loading">⏳ Loading...</p>
{:else if state === "EMPTY"}
    <p class="state-banner empty">— No data to show —</p>
{:else if state === "FORBIDDEN"}
    <p class="state-banner forbidden">🔒 You don't have permission to view this.</p>
{:else if state === "ERROR"}
    <p class="state-banner error">⚠ {message ?? "Something went wrong."}</p>
{/if}

<style>
    .state-banner {
        padding: 16px;
        text-align: center;
        font-size: 13px;
        border-radius: var(--radius-sm);
    }
    .loading { color: var(--text-secondary); }
    .empty { color: var(--text-muted); }
    .forbidden { color: var(--warning-700); background: var(--warning-50); }
    .error { color: var(--error-700); background: var(--error-50); }
</style>