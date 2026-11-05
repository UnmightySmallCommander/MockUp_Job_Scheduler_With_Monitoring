import { describe, it, expect } from "vitest";
import { readFileSync } from "node:fs";
import { formatCount } from "../src/lib/componentView";

describe("formatCount (PRD 1)", () => {
    it("shows a number as it is, 0 as 0, and a missing figure as a dash (never a made-up 0)", () => {
        expect(formatCount(7)).toBe("7");
        expect(formatCount(0)).toBe("0");
        expect(formatCount(undefined)).toBe("—");
        expect(formatCount(null)).toBe("—");
        expect(formatCount(Number.NaN)).toBe("—");
    });
});

describe("Queues table (PRD 1)", () => {
    const src = readFileSync("src/lib/QueueList.svelte", "utf8");
    it("has a header and a cell for every new queue number", () => {
        for (const h of ["Waiting", "Running", "Incoming", "Failing", "Retries", "Max deliveries"]) expect(src).toContain(`<span>${h}</span>`);
        for (const f of ["LagCount", "RunningCount", "IngressPerMinute", "FailedPerMinute", "RetriesPerMinute", "MaxDeliveryCount"]) expect(src).toContain(`q.${f}`);
    });
    it("has one grid column per header", () => {
        const headers = (src.match(/<div class="queue-row header">([\s\S]*?)<\/div>/)![1].match(/<span>/g) ?? []).length;
        const cols = src.match(/grid-template-columns:\s*([^;]+);/)![1].trim().split(/\s+/).length;
        expect(cols).toBe(headers);
    });
});
