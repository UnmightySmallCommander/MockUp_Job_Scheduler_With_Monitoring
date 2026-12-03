import { describe, it, expect } from "vitest";
import { readFileSync } from "node:fs";
import { detectorVersionText, scanStatusLabel, SCAN_STATUS_FILTERS, triggerLabel, rollbackPrompt } from "../src/lib/policyView";

describe("detectorVersionText", () => {
    it("shows v<version>, and says plainly when there is none", () => {
        expect(detectorVersionText("3")).toBe("v3");
        expect(detectorVersionText(" 1.2 ")).toBe("v1.2");
        expect(detectorVersionText("")).toBe("no version");
        expect(detectorVersionText("   ")).toBe("no version");
        expect(detectorVersionText(undefined)).toBe("no version");
        expect(detectorVersionText(null)).toBe("no version");
    });
});

describe("scanStatusLabel", () => {
    it("words every status the server can send", () => {
        expect(scanStatusLabel("SCAN_ERROR", 3)).toBe("Scan Error");
        expect(scanStatusLabel("SCANNING", 0)).toBe("Scanning");
        expect(scanStatusLabel("BLOCKED", 2)).toBe("Blocked (2)");
        expect(scanStatusLabel("BLOCKED", 0)).toBe("Blocked");
        expect(scanStatusLabel("TRANSFORMED", 1)).toBe("Transformed (1)");
        expect(scanStatusLabel("CLEAN", 0)).toBe("Clean");
        expect(scanStatusLabel("DETECTED", 4)).toBe("4 found");
    });
    it("falls back to the raw status, or a dash, for one it does not know", () => {
        expect(scanStatusLabel("NOT_SCANNED", 0)).toBe("NOT_SCANNED");
        expect(scanStatusLabel("", 0)).toBe("—");
        expect(scanStatusLabel(undefined, 0)).toBe("—");
    });
    it("a scan error is never reported as findings, whatever the count", () => {
        expect(scanStatusLabel("SCAN_ERROR", 9)).not.toContain("found");
    });
});

describe("SCAN_STATUS_FILTERS", () => {
    it("offers every status the server filters by, once each, All first", () => {
        const values = SCAN_STATUS_FILTERS.map((o) => o.value);
        expect(values).toEqual(["", "CLEAN", "DETECTED", "TRANSFORMED", "BLOCKED", "SCAN_ERROR"]);
    });
});

describe("triggerLabel", () => {
    it("calls out a rollback and names the rest", () => {
        expect(triggerLabel("ROLLBACK")).toBe("Rollback");
        expect(triggerLabel("MANUAL_RELOAD")).toBe("Reload");
        expect(triggerLabel("STARTUP")).toBe("Startup");
        expect(triggerLabel("SOMETHING_NEW")).toBe("SOMETHING_NEW");
        expect(triggerLabel("")).toBe("—");
        expect(triggerLabel(undefined)).toBe("—");
    });
});

describe("rollbackPrompt", () => {
    it("names the revision and what will happen", () => {
        const t = rollbackPrompt({ name: "default", version: 4, checksum: "0123456789abcdef" });
        expect(t).toContain("default v4");
        expect(t).toContain("01234567");
        expect(t).not.toContain("89abcdef"); // only the short form
        expect(t).toContain("policy file is rewritten");
        expect(t).toContain("rollback");
    });
});

// Source shape: what the unit tests above cannot see (a component that stopped calling the helper, or skipped the confirmation).
const read = (p: string) => readFileSync(p, "utf8");

describe("components", () => {
    it("the findings list no longer claims every detector is unversioned", () => {
        const s = read("src/lib/PIIFindingsList.svelte");
        expect(s).not.toContain("(unversioned)");
        expect(s).not.toContain("not versioned in this system yet");
        expect(s).toContain("detectorVersionText(f.detector_version)");
    });
    it("the run list words and filters the scan status through the shared helpers", () => {
        const s = read("src/lib/RunList.svelte");
        expect(s).toContain("scanStatusLabel(row.ScanStatus");
        expect(s).toContain("{#each SCAN_STATUS_FILTERS as opt");
        expect(s).not.toContain('<option value="DETECTED">');
    });
    it("a rollback is confirmed BEFORE the request is sent", () => {
        const s = read("src/lib/PolicyDashboardCard.svelte");
        const fn = s.slice(s.indexOf("async function doRollback"));
        expect(fn.indexOf("window.confirm(rollbackPrompt(rev))")).toBeGreaterThan(-1);
        expect(fn.indexOf("window.confirm")).toBeLessThan(fn.indexOf("rollbackPolicy(rev.checksum)"));
    });
    it("the active revision has no roll back button, and the button is off while one is running", () => {
        const s = read("src/lib/PolicyDashboardCard.svelte");
        expect(s).toMatch(/\{#if rev\.active\}[\s\S]*\{:else\}<button[^>]*disabled=\{rollingBack\}/);
    });
    it("the card asks the server for the active policy at the route that exists", () => {
        const s = read("src/lib/api.ts");
        expect(s).toContain("apiFetch(`/pii/policy`)");
        expect(s).not.toContain("/pii/policy/active");
    });
    it("a rollback is a POST of the checksum as JSON", () => {
        const s = read("src/lib/api.ts");
        expect(s).toContain("`/pii/policy/rollback`");
        expect(s).toContain('method: "POST"');
        expect(s).toContain("JSON.stringify({ checksum })");
    });
    it("a rollback failure shows the server's reason", () => {
        const s = read("src/lib/PolicyDashboardCard.svelte");
        expect(s).toContain("rollbackError = errorMessage(e)");
        expect(s).toContain("{#if rollbackError}");
    });
});
