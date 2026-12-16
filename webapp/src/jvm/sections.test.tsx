import { describe, expect, it } from "vitest";
import { jvmDiagnosticsSections } from "./sections";

const patchesSection = (patched: number | undefined) => jvmDiagnosticsSections({ agent: "java/test", patched }).find(section => section.id === "patches")!;

describe("the Patches tab count", () => {
  it.each([0, 3])("is the number of patched classes when the register is read (%i)", patched => {
    expect(patchesSection(patched).count).toBe(patched);
  });

  it("is absent, not zero, while the register cannot be read", () => {
    expect(patchesSection(undefined)).not.toHaveProperty("count");
  });

  it("is carried by no other tab", () => {
    const others = jvmDiagnosticsSections({ agent: "java/test", patched: 3 }).filter(section => section.id !== "patches");
    expect(others.some(section => "count" in section)).toBe(false);
  });
});
