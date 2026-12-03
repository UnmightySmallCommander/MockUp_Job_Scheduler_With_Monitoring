import { describe, it, expect } from "vitest";
import { readdirSync, readFileSync, statSync } from "node:fs";
import { join, relative } from "node:path";
import { showsData, dataStateNote } from "../src/lib/pageState";
import { deriveState, type DataState } from "../src/lib/dataState";

const ALL: DataState[] = ["INITIAL_LOADING", "REFRESHING", "EMPTY", "READY", "STALE", "PARTIAL", "ERROR", "FORBIDDEN"];

describe("Batch 8 (RFC-009 §18): which states keep the data on screen", () => {
    it("shows data for READY, REFRESHING, STALE and PARTIAL only", () => {
        expect(ALL.filter(showsData)).toEqual(["REFRESHING", "READY", "STALE", "PARTIAL"]);
    });

    it("a failed refresh after a good load is STALE, not ERROR", () => {
        const failed = new Error("boom");
        expect(deriveState({ hasLoadedOnce: true, hasLoadedSuccessfully: true, isFetching: false, error: failed, isEmpty: false })).toBe("STALE");
        expect(deriveState({ hasLoadedOnce: true, hasLoadedSuccessfully: false, isFetching: false, error: failed, isEmpty: false })).toBe("ERROR");
    });

    it("a partly unavailable source is PARTIAL, but empty still wins", () => {
        expect(deriveState({ hasLoadedOnce: true, hasLoadedSuccessfully: true, isFetching: false, error: null, isEmpty: false, isPartial: true })).toBe("PARTIAL");
        expect(deriveState({ hasLoadedOnce: true, hasLoadedSuccessfully: true, isFetching: false, error: null, isEmpty: true, isPartial: true })).toBe("EMPTY");
    });

    it("words the note, and says nothing for the other states", () => {
        expect(dataStateNote("STALE", "request failed: 500", null)).toBe("Showing the last data that loaded. The latest refresh failed: request failed: 500");
        expect(dataStateNote("STALE", null, null)).toBe("Showing the last data that loaded. The latest refresh failed.");
        expect(dataStateNote("PARTIAL", null, "alert counts for 2 queue(s)")).toBe("Some data is unavailable: alert counts for 2 queue(s)");
        expect(dataStateNote("PARTIAL", null, null)).toBe("Some data is unavailable.");
        for (const s of ALL.filter((x) => x !== "STALE" && x !== "PARTIAL")) expect(dataStateNote(s, "x", "y")).toBeNull();
    });
});

// The gap this batch closed: deriveState could return STALE, but no page passed what it needs. These read the source, so a page that
// goes back to the old shape fails here.
const SRC = join(__dirname, "..", "src");
function walk(dir: string): string[] {
    return readdirSync(dir).flatMap((n) => {
        const p = join(dir, n);
        return statSync(p).isDirectory() ? walk(p) : [p];
    });
}
const svelte = walk(SRC).filter((f) => f.endsWith(".svelte"));
const rel = (f: string) => relative(SRC, f).replace(/\\/g, "/");
const callers = svelte.filter((f) => /deriveState\(\{/.test(readFileSync(f, "utf8")));

describe("Batch 8 lint: every page that derives a data state can show STALE and PARTIAL", () => {
    it("there are 18 such pages", () => {
        expect(callers.length).toBe(18);
    });

    it("each passes hasLoadedSuccessfully to deriveState", () => {
        const offenders = callers.filter((f) => !/deriveState\(\{[^}]*hasLoadedSuccessfully/s.test(readFileSync(f, "utf8")));
        expect(offenders.map(rel)).toEqual([]);
    });

    it("each records a good load, so a later failure keeps the old data", () => {
        const offenders = callers.filter((f) => !/hasLoadedSuccessfully = true/.test(readFileSync(f, "utf8")));
        expect(offenders.map(rel)).toEqual([]);
    });

    it("each keeps its content up for STALE and PARTIAL (no page tests READY/REFRESHING alone)", () => {
        const offenders = callers.filter((f) => /state === "READY" \|\| state === "REFRESHING"/.test(readFileSync(f, "utf8")) || !/showsData\(state\)/.test(readFileSync(f, "utf8")));
        expect(offenders.map(rel)).toEqual([]);
    });

    it("each shows the note above kept data", () => {
        const offenders = callers.filter((f) => !/<DataStateNote /.test(readFileSync(f, "utf8")));
        expect(offenders.map(rel)).toEqual([]);
    });

    it("no page puts its own {#if error} in front of the state banner (it hid ERROR, FORBIDDEN and STALE on 3 cards)", () => {
        const offenders = callers.filter((f) => /\{#if error\}/.test(readFileSync(f, "utf8")));
        expect(offenders.map(rel)).toEqual([]);
    });

    it("a page with a partly unavailable source passes isPartial", () => {
        const withPartial = callers.filter((f) => /isPartial: partialNote !== null/.test(readFileSync(f, "utf8"))).map(rel).sort();
        expect(withPartial).toEqual([
            "lib/PolicyDashboardCard.svelte", "lib/QueueList.svelte", "lib/RunCards.svelte", "lib/ScheduleList.svelte", "lib/WorkerList.svelte",
            "routes/Components.svelte",
        ]);
    });
});

describe("Batch 8 lint: aggregates come from the server (RFC-009 §25)", () => {
    const text = (name: string) => readFileSync(join(SRC, name), "utf8");

    it("the queue trend is the server's, not worked out from sample history", () => {
        expect(text("lib/QueueList.svelte")).not.toMatch(/computeTrend|PendingCount\s*[<>]/);
        expect(text("lib/QueueList.svelte")).toMatch(/trendArrow\(q\.trend\)/);
    });

    it("schedule tiles add up the server's run summaries instead of fetching every schedule's runs", () => {
        const t = text("lib/ScheduleHealthCards.svelte");
        expect(t).not.toMatch(/getScheduleDetail|recent_runs/);
        expect(t).toMatch(/run_summary/);
    });

    it("alert and PII tiles read the summary endpoints, not a fetched page of rows", () => {
        expect(text("lib/AlertHealthCards.svelte")).toMatch(/getAlertSummary/);
        expect(text("lib/AlertHealthCards.svelte")).not.toMatch(/getAlerts\(/);
        expect(text("lib/PIIHealthCards.svelte")).toMatch(/getPIISummary/);
        expect(text("lib/PIIHealthCards.svelte")).not.toMatch(/getPIIFindings/);
    });
});
