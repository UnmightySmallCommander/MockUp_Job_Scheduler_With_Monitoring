<script lang="ts">
    import type { DataState } from "./dataState";
    import { dataStateNote } from "./pageState";
    import { recordBannerShown } from "./telemetry";

    export let state: DataState;
    export let message: string | null = null;
    export let partialNote: string | null = null;

    // Counts the transition into STALE once (RFC-009 §23 stale-data banner frequency), not every re-render.
    let lastRecorded: string | undefined;
    $: if (state === "STALE" && lastRecorded !== "STALE") {
        recordBannerShown("STALE");
        lastRecorded = "STALE";
    } else if (state !== "STALE") {
        lastRecorded = undefined;
    }
    $: text = dataStateNote(state, message, partialNote);
</script>

{#if text}
    <p class="state-note" class:stale={state === "STALE"} class:partial={state === "PARTIAL"} role="status">
        {state === "STALE" ? "⏱ Stale" : "◐ Partial"} — {text}
    </p>
{/if}

<style>
    .state-note {
        margin: 0 0 8px;
        padding: 8px 12px;
        font-size: 12px;
        border-radius: var(--radius-sm);
    }
    .stale { color: var(--warning-700); background: var(--warning-50); }
    .partial { color: var(--info-700); background: var(--info-50); }
</style>
