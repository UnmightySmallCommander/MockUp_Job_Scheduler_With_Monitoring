import { describe, it, expect, vi, afterEach } from "vitest";
import { parsePollingConfig, POLLING_DEFAULTS } from "../src/lib/pollingConfig";

describe("PRD 8 / s57: polling-fallback settings", () => {
    it("uses the defaults when nothing is set", () => {
        expect(parsePollingConfig({})).toEqual(POLLING_DEFAULTS);
        expect(POLLING_DEFAULTS).toEqual({ intervalMs: 10_000, maxDurationMs: 300_000, graceMs: 5_000 });
    });

    it("reads valid values", () => {
        expect(parsePollingConfig({ VITE_POLL_FALLBACK_INTERVAL_MS: "2000", VITE_POLL_FALLBACK_MAX_MS: "60000", VITE_POLL_FALLBACK_GRACE_MS: "0" })).toEqual({
            intervalMs: 2000,
            maxDurationMs: 60000,
            graceMs: 0,
        });
    });

    it("falls back per field on a typo, a fraction, a negative or an out-of-range value", () => {
        for (const bad of ["abc", "1.5", "-5", "999", "999999999", "", " "]) {
            expect(parsePollingConfig({ VITE_POLL_FALLBACK_INTERVAL_MS: bad }).intervalMs).toBe(10_000);
        }
        expect(parsePollingConfig({ VITE_POLL_FALLBACK_GRACE_MS: "70000" }).graceMs).toBe(5_000);
    });

    it("rejects an interval longer than the whole polling window", () => {
        expect(parsePollingConfig({ VITE_POLL_FALLBACK_INTERVAL_MS: "200000", VITE_POLL_FALLBACK_MAX_MS: "20000" })).toEqual(POLLING_DEFAULTS);
    });
});

describe("PRD 8 / s57: the fallback actually uses the setting", () => {
    afterEach(() => {
        vi.useRealTimers();
        vi.resetModules();
        vi.unstubAllEnvs();
    });

    it("polls at VITE_POLL_FALLBACK_INTERVAL_MS when the caller passes no interval", async () => {
        vi.stubEnv("VITE_POLL_FALLBACK_INTERVAL_MS", "2000");
        vi.stubEnv("VITE_POLL_FALLBACK_GRACE_MS", "0");
        vi.resetModules();
        vi.useFakeTimers();
        const { startBoundedFallback } = await import("../src/lib/liveRefreshTrigger");
        const refetch = vi.fn();
        const fb = startBoundedFallback(refetch, {});
        fb.onBad();
        vi.advanceTimersByTime(1);
        refetch.mockClear();
        vi.advanceTimersByTime(6100);
        expect(refetch.mock.calls.length).toBe(3); // 2s, 4s, 6s (the 10 s default would give none)
        fb.stop();
    });
});
