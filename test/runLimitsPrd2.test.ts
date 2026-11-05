import { describe, it, expect } from "vitest";
import { readFileSync } from "node:fs";
import { formatLimitSeconds, stageBadgeClass, stageBadgeLabel, timeoutProgressPercent } from "../src/lib/runLimits";
import type { RunLimits } from "../src/lib/api";

const limits = (over: Partial<RunLimits>): RunLimits => ({
    expected_duration_seconds: 30,
    warning_after_seconds: 60,
    timeout_seconds: 90,
    elapsed_seconds: 10,
    stage: "OK",
    ...over,
});

describe("stage badge", () => {
    it("says nothing for a run that is fine, not started, or has no limits", () => {
        expect(stageBadgeLabel(limits({ stage: "OK" }))).toBe("");
        expect(stageBadgeLabel(limits({ stage: "NOT_STARTED", elapsed_seconds: null }))).toBe("");
        expect(stageBadgeLabel(undefined)).toBe("");
        expect(stageBadgeClass(undefined)).toBe("");
    });
    it("names each stage and colours past-timeout differently from the earlier two", () => {
        expect(stageBadgeLabel(limits({ stage: "PAST_EXPECTED" }))).toBe("Past expected");
        expect(stageBadgeLabel(limits({ stage: "WARNING" }))).toBe("Approaching timeout");
        expect(stageBadgeLabel(limits({ stage: "TIMED_OUT" }))).toBe("Past timeout");
        expect(stageBadgeClass(limits({ stage: "PAST_EXPECTED" }))).toBe("limit-warn");
        expect(stageBadgeClass(limits({ stage: "WARNING" }))).toBe("limit-warn");
        expect(stageBadgeClass(limits({ stage: "TIMED_OUT" }))).toBe("limit-bad");
    });
});

describe("formatLimitSeconds", () => {
    it("is readable and shows 'not set' for 0 or missing", () => {
        expect(formatLimitSeconds(90)).toBe("90s");
        expect(formatLimitSeconds(120)).toBe("2m");
        expect(formatLimitSeconds(150)).toBe("2m 30s");
        expect(formatLimitSeconds(3600)).toBe("60m");
        expect(formatLimitSeconds(7200)).toBe("2h");
        expect(formatLimitSeconds(5400 + 7200)).toBe("3h 30m");
        expect(formatLimitSeconds(0)).toBe("not set");
        expect(formatLimitSeconds(null)).toBe("not set");
        expect(formatLimitSeconds(undefined)).toBe("not set");
    });
});

describe("timeoutProgressPercent", () => {
    it("is a percentage of the timeout, capped at 100, null when it cannot be worked out", () => {
        expect(timeoutProgressPercent(limits({ elapsed_seconds: 45 }))).toBe(50);
        expect(timeoutProgressPercent(limits({ elapsed_seconds: 500 }))).toBe(100);
        expect(timeoutProgressPercent(limits({ elapsed_seconds: null }))).toBeNull();
        expect(timeoutProgressPercent(limits({ timeout_seconds: 0 }))).toBeNull();
        expect(timeoutProgressPercent(undefined)).toBeNull();
    });
});

describe("Run list and detail (PRD 2)", () => {
    const src = readFileSync("src/lib/RunList.svelte", "utf8");
    it("shows the badge in the list and a Limits section in the detail, both only when the server sent limits", () => {
        expect(src).toContain("stageBadgeLabel(row.limits)");
        expect(src).toMatch(/\{#if runDetail\.run\.limits\}/);
        expect(src).toContain("Limits for this job type");
    });
    it("does not work out a stage in the browser (the server does)", () => {
        expect(src).not.toMatch(/elapsed_seconds\s*[<>]/);
        expect(readFileSync("src/lib/runLimits.ts", "utf8")).not.toMatch(/elapsed_seconds\s*[<>]/);
    });
});
