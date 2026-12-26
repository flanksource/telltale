import { useState } from "react";
import { fireEvent, render, screen } from "@testing-library/react";
import { JsonSchemaForm, type JsonSchemaObject } from "@flanksource/clicky-ui/components";
import { describe, expect, it, vi } from "vitest";
import { durationFormExtension, parseDuration } from "./durationFormat";

const schema: JsonSchemaObject = {
  type: "object",
  properties: { minDuration: { type: "string", format: "duration", title: "Minimum duration" } },
};

/** A form that keeps its value, as the capture list does, and reports each change. */
function renderForm(initial: Record<string, unknown>) {
  const onChange = vi.fn();
  function Harness() {
    const [value, setValue] = useState(initial);
    return <JsonSchemaForm schema={schema} value={value} onChange={next => { onChange(next); setValue(next); }} extensions={[durationFormExtension]} idPrefix="t" showPreferencesMenu={false} persistPreferences={false} applyDefaults={false} />;
  }
  render(<Harness />);
  return onChange;
}

const amount = () => screen.getByRole("spinbutton", { name: "Minimum duration amount" });
const unit = () => screen.getByRole("combobox", { name: "Minimum duration unit" });

describe("the duration format", () => {
  it.each([
    ["250ms", { amount: "250", unit: "ms" }],
    ["30s", { amount: "30", unit: "s" }],
    ["1m30s", { amount: "90", unit: "s" }],
    ["2h", { amount: "2", unit: "h" }],
    ["120m", { amount: "120", unit: "m" }],
    ["1.5s", { amount: "1.5", unit: "s" }],
    ["1h30m", { amount: "90", unit: "m" }],
    ["1500us", { amount: "1.5", unit: "ms" }],
  ])("reads the Go duration %s as a picker amount and unit", (text, expected) => {
    expect(parseDuration(text)).toEqual(expected);
  });

  it.each(["", "fast", "10", "5d"])("rejects %j as a Go duration", text => {
    expect(parseDuration(text)).toBeUndefined();
  });

  it("shows a stored duration as an amount and a unit", () => {
    renderForm({ minDuration: "1m30s" });
    expect(amount()).toHaveValue(90);
    expect(unit()).toHaveValue("s");
  });

  it("writes the amount and unit back as a Go duration, and clears it when the amount is emptied", () => {
    const onChange = renderForm({});
    expect(unit()).toHaveValue("ms");
    fireEvent.change(amount(), { target: { value: "250" } });
    expect(onChange).toHaveBeenLastCalledWith({ minDuration: "250ms" });
    fireEvent.change(unit(), { target: { value: "s" } });
    expect(onChange).toHaveBeenLastCalledWith({ minDuration: "250s" });
    fireEvent.change(amount(), { target: { value: "" } });
    expect(onChange.mock.lastCall?.[0]).not.toHaveProperty("minDuration", expect.anything());
  });
});
