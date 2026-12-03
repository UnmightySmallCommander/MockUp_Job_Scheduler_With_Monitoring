import { describe, it, expect } from "vitest";
import { readFileSync } from "node:fs";
import { definitionLabel, metadataEntries, triggerLabel } from "../src/lib/runIdentity";

describe("triggerLabel", () => {
    it("names each trigger and shows a dash for a run from before the field existed", () => {
        expect(triggerLabel("API")).toBe("API submission");
        expect(triggerLabel("SCHEDULE")).toBe("Schedule");
        expect(triggerLabel("RETRY")).toBe("Retry");
        expect(triggerLabel("RERUN")).toBe("Rerun");
        expect(triggerLabel("")).toBe("—");
        expect(triggerLabel(undefined)).toBe("—");
        expect(triggerLabel("SOMETHING_NEW")).toBe("—");
    });
});

describe("definitionLabel", () => {
    it("reads an ad hoc id as the job type and shows a schedule id as it is", () => {
        expect(definitionLabel("adhoc:report")).toBe("report (ad hoc)");
        expect(definitionLabel("01JABCDEF")).toBe("01JABCDEF");
        expect(definitionLabel("adhoc:")).toBe("? (ad hoc)");
        expect(definitionLabel("")).toBe("—");
        expect(definitionLabel(undefined)).toBe("—");
    });
});

describe("metadataEntries", () => {
    it("is sorted by key and empty for none", () => {
        expect(metadataEntries({ b: "2", a: "1" })).toEqual([["a", "1"], ["b", "2"]]);
        expect(metadataEntries(undefined)).toEqual([]);
        expect(metadataEntries(null)).toEqual([]);
        expect(metadataEntries({})).toEqual([]);
    });
});

describe("Run detail (PRD 3)", () => {
    const src = readFileSync("src/lib/RunList.svelte", "utf8");
    it("shows trigger, definition and metadata, and says when a run has its own limits", () => {
        expect(src).toContain("triggerLabel(runDetail.run.trigger_type)");
        expect(src).toContain("definitionLabel(runDetail.run.job_definition_id)");
        expect(src).toContain("metadataEntries(runDetail.run.metadata)");
        expect(src).toContain("limits.has_run_override");
        expect(src).toContain("{#if metadataEntries(runDetail.run.metadata).length > 0}"); // no empty Metadata row for a run without any
    });
    it("renders metadata as text, never as markup", () => {
        expect(src).not.toMatch(/\{@html[^}]*metadata/);
    });
});
