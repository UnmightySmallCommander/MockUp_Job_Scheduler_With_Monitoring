import { describe, it, expect } from "vitest";
import { readFileSync } from "node:fs";
import { heldLabel, heldSummary, policyOutdated, processLabel, queuesLabel, uptimeLabel } from "../src/lib/workerView";

describe("uptimeLabel", () => {
    it("steps through seconds, minutes, hours and days", () => {
        expect(uptimeLabel(0)).toBe("0s");
        expect(uptimeLabel(59)).toBe("59s");
        expect(uptimeLabel(60)).toBe("1m");
        expect(uptimeLabel(3599)).toBe("59m");
        expect(uptimeLabel(3600)).toBe("1h 0m");
        expect(uptimeLabel(5400)).toBe("1h 30m");
        expect(uptimeLabel(86399)).toBe("23h 59m");
        expect(uptimeLabel(86400)).toBe("1d 0h");
        expect(uptimeLabel(90061)).toBe("1d 1h");
    });
    it("is a dash when the server sent nothing usable", () => {
        expect(uptimeLabel(undefined)).toBe("—");
        expect(uptimeLabel(null)).toBe("—");
        expect(uptimeLabel(-1)).toBe("—");
        expect(uptimeLabel(Number.NaN)).toBe("—");
    });
    it("drops fractions instead of rounding up", () => {
        expect(uptimeLabel(59.9)).toBe("59s");
    });
});

describe("processLabel", () => {
    it("shows a real pid and a dash for none", () => {
        expect(processLabel(4242)).toBe("4242");
        expect(processLabel(0)).toBe("—");
        expect(processLabel(-1)).toBe("—");
        expect(processLabel(undefined)).toBe("—");
    });
});

describe("queuesLabel", () => {
    it("lists the queues, says none for a component that consumes none, and a dash for an older backend", () => {
        expect(queuesLabel(["tasks:stream"])).toBe("tasks:stream");
        expect(queuesLabel(["a", "b"])).toBe("a, b");
        expect(queuesLabel([])).toBe("none");
        expect(queuesLabel(undefined)).toBe("—");
        expect(queuesLabel(null)).toBe("—");
    });
});

describe("heldLabel and heldSummary", () => {
    it("labels only a positive count", () => {
        expect(heldLabel(2)).toBe("2 held");
        expect(heldLabel(0)).toBe("");
        expect(heldLabel(-1)).toBe("");
        expect(heldLabel(undefined)).toBe("");
    });
    it("counts offline workers that hold attempts, and the attempts", () => {
        expect(heldSummary([{ held_attempts: 2 }, { held_attempts: 0 }, {}, { held_attempts: 3 }])).toEqual({ workers: 2, attempts: 5 });
        expect(heldSummary([])).toEqual({ workers: 0, attempts: 0 });
    });
});

describe("policyOutdated", () => {
    it("is true only for an explicit false", () => {
        expect(policyOutdated({ policy_current: false })).toBe(true);
        expect(policyOutdated({ policy_current: true })).toBe(false);
        expect(policyOutdated({})).toBe(false);
    });
});

describe("the Workers screens use the server's numbers", () => {
    const list = readFileSync("src/lib/WorkerList.svelte", "utf8");
    const cards = readFileSync("src/lib/WorkerHealthCards.svelte", "utf8");

    it("shows process, queues and uptime from the helpers, and no longer a dash placeholder", () => {
        expect(list).toContain("processLabel(w.process_id)");
        expect(list).toContain("queuesLabel(w.queues)");
        expect(list).toContain("uptimeLabel(w.uptime_seconds)");
        expect(list).not.toContain("no\n                            queue association");
        expect(list).not.toContain('class="gap"');
    });
    it("flags held attempts and an old policy, and lists the held attempts in the detail", () => {
        expect(list).toContain("heldLabel(w.held_attempts)");
        expect(list).toContain("policyOutdated(w)");
        expect(list).toContain("detail.worker.held_by_offline");
    });
    it("fills the Workers card that used to be an explicit gap", () => {
        expect(cards).toContain("heldSummary(workers)");
        expect(cards).toContain("Held by Offline Workers");
        expect(cards).not.toContain("gap-card");
    });
});
