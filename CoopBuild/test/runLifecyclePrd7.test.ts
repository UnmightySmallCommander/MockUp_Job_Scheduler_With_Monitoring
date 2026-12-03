import { describe, it, expect } from "vitest";
import { readFileSync } from "node:fs";
import { canCancel, cancelConfirmText, findingsLabel, previousFailuresLabel, retryStageHint, retryStageLabel, summaryDuration } from "../src/lib/runLifecycleView";

describe("retryStageLabel", () => {
    it("words the PRD's seven stages and the two end states", () => {
        const stages = ["scheduled", "waiting", "created", "queued", "executing", "succeeded", "exhausted", "failed", "cancelled"];
        for (const s of stages) {
            expect(retryStageLabel(s)).not.toBe("");
            expect(retryStageLabel(s)).not.toBe(s); // a real label, not the raw word
            expect(retryStageHint(s)).not.toBe("");
        }
        expect(retryStageLabel("exhausted")).toBe("Retries exhausted");
    });
    it("says nothing for no stage, and shows an unknown one as the server wrote it", () => {
        expect(retryStageLabel("")).toBe("");
        expect(retryStageLabel(undefined)).toBe("");
        expect(retryStageLabel(null)).toBe("");
        expect(retryStageLabel("future_stage")).toBe("future_stage");
        expect(retryStageHint("future_stage")).toBe("");
    });
});

describe("canCancel: only before a worker starts the run", () => {
    it("offers the button for Pending and Queued only", () => {
        expect(canCancel("Pending")).toBe(true);
        expect(canCancel("Queued")).toBe(true);
        for (const s of ["Running", "Completed", "Failed", "Blocked", "Cancelled", "", undefined, null]) expect(canCancel(s as string)).toBe(false);
    });
    it("names the run in the confirmation and says a cancelled run is not restarted", () => {
        expect(cancelConfirmText("abc")).toContain("abc");
        expect(cancelConfirmText("abc")).toMatch(/rerun/);
    });
});

describe("summaryDuration: the PRD's 6m13s and 27s", () => {
    it("formats seconds, minutes and hours", () => {
        expect(summaryDuration(373)).toBe("6m13s");
        expect(summaryDuration(27)).toBe("27s");
        expect(summaryDuration(0)).toBe("0s");
        expect(summaryDuration(60)).toBe("1m0s");
        expect(summaryDuration(3661)).toBe("1h 1m 1s");
        expect(summaryDuration(26.9)).toBe("26s");
    });
    it("is a dash when not known or not finished", () => {
        expect(summaryDuration(null)).toBe("—");
        expect(summaryDuration(undefined)).toBe("—");
        expect(summaryDuration(-1)).toBe("—");
        expect(summaryDuration(Number.NaN)).toBe("—");
    });
});

describe("findings and previous failures", () => {
    it("pluralises", () => {
        expect(findingsLabel(1)).toBe("1 finding");
        expect(findingsLabel(0)).toBe("0 findings");
        expect(previousFailuresLabel(0)).toBe("None");
        expect(previousFailuresLabel(1)).toBe("Previous failure");
        expect(previousFailuresLabel(3)).toBe("3 previous failures");
        expect(previousFailuresLabel(undefined)).toBe("None");
    });
});

describe("source lint", () => {
    const list = readFileSync("src/lib/RunList.svelte", "utf8");
    const panel = readFileSync("src/lib/ChainSummaryPanel.svelte", "utf8");
    it("the run list asks before cancelling, and offers cancel only through canCancel", () => {
        expect(list).toContain("window.confirm(cancelConfirmText(row.JobId))");
        expect(list).toContain("{#if canCancel(runDetail.run.Status)}");
        expect(list).toContain("<ChainSummaryPanel");
        expect(list).toContain('<option value="Cancelled">Cancelled</option>');
    });
    it("shows server text, never raw HTML", () => {
        expect(panel).not.toMatch(/\{@html/);
    });
});
