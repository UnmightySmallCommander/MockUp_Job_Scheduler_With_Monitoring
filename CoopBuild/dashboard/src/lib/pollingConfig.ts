// PRD s57 (PRD 8): the polling-fallback timings are settings, not constants buried in the code. They are read once, at build/start,
// from VITE_* variables (Vite only exposes variables with that prefix to the browser). A missing, non-numeric or out-of-range value
// falls back to its default, so a typo can never leave a screen without its safety net.

export interface PollingConfig {
    intervalMs: number; // how often to refetch while the live stream is unusable
    maxDurationMs: number; // how long to keep polling before giving up
    graceMs: number; // how long the connection must stay bad before polling starts
}

export const POLLING_DEFAULTS: PollingConfig = { intervalMs: 10_000, maxDurationMs: 300_000, graceMs: 5_000 };

const LIMITS = {
    intervalMs: [1_000, 300_000],
    maxDurationMs: [10_000, 3_600_000],
    graceMs: [0, 60_000],
} as const;

function pick(raw: unknown, key: keyof PollingConfig): number {
    if (typeof raw !== "string" && typeof raw !== "number") return POLLING_DEFAULTS[key];
    const text = String(raw).trim();
    if (!/^\d+$/.test(text)) return POLLING_DEFAULTS[key];
    const n = Number(text);
    const [lo, hi] = LIMITS[key];
    return n >= lo && n <= hi ? n : POLLING_DEFAULTS[key];
}

export function parsePollingConfig(env: Record<string, unknown>): PollingConfig {
    const cfg: PollingConfig = {
        intervalMs: pick(env.VITE_POLL_FALLBACK_INTERVAL_MS, "intervalMs"),
        maxDurationMs: pick(env.VITE_POLL_FALLBACK_MAX_MS, "maxDurationMs"),
        graceMs: pick(env.VITE_POLL_FALLBACK_GRACE_MS, "graceMs"),
    };
    // polling longer than one interval is the point of "bounded"; an interval above the total would never poll at all
    if (cfg.intervalMs > cfg.maxDurationMs) return { ...POLLING_DEFAULTS };
    return cfg;
}

export const polling: PollingConfig = parsePollingConfig(import.meta.env as Record<string, unknown>);
