import { render, screen, within } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import type { HostUsage } from "./api";
import { HostStrip, toneOf } from "./HostStrip";

const GiB = 1024 * 1024 * 1024;

const host: HostUsage = {
  cores: 8, cpuUserPercent: 12.34, cpuSystemPercent: 5.5, cpuIdlePercent: 82.16,
  memoryUsedBytes: 8 * GiB, memoryTotalBytes: 16 * GiB, swapUsedBytes: 1 * GiB, swapTotalBytes: 4 * GiB,
  diskReadOps: 120.4, diskWriteOps: 80, diskReadBps: 3 * 1024 * 1024, diskWriteBps: 512 * 1024, load1: 1.5, load5: 2.25, load15: 3,
};

// A metric tile has no role of its own: it is found by the metric it labels, and its bar by the fill the library marks.
const tile = (strip: HTMLElement, label: string) => {
  const element = strip.querySelector<HTMLElement>(`[data-metric="${label}"]`);
  if (!element) throw new Error(`no tile labelled ${label}`);
  return element;
};
const bar = (element: HTMLElement) => element.querySelector<HTMLElement>("[data-metric-bar]");

describe("HostStrip", () => {
  it("shows the CPU split between processes and the kernel as bars filled to their share of all cores", () => {
    render(<HostStrip host={host} />);
    const strip = screen.getByRole("region", { name: "Host" });
    expect(tile(strip, "CPU user")).toHaveTextContent("CPU user12.3%");
    expect(bar(tile(strip, "CPU user"))!.style.width).toBe("12.34%");
    expect(tile(strip, "CPU kernel")).toHaveTextContent("CPU kernel5.5%");
    expect(bar(tile(strip, "CPU kernel"))!.style.width).toBe("5.5%");
  });

  it("shows memory and swap as bars with their use of the total", () => {
    render(<HostStrip host={host} />);
    const strip = screen.getByRole("region", { name: "Host" });
    expect(tile(strip, "Memory")).toHaveTextContent("Memory8 GiB of 16 GiB");
    expect(bar(tile(strip, "Memory"))!.style.width).toBe("50%");
    expect(tile(strip, "Swap")).toHaveTextContent("Swap1 GiB of 4 GiB");
    expect(bar(tile(strip, "Swap"))!.style.width).toBe("25%");
  });

  it("says there is no swap, without a bar, for a host with none", () => {
    render(<HostStrip host={{ ...host, swapUsedBytes: 0, swapTotalBytes: 0 }} />);
    const swap = tile(screen.getByRole("region", { name: "Host" }), "Swap");
    expect(swap).toHaveTextContent("Swapno swap");
    expect(bar(swap)).toBeNull();
  });

  it.each([[0, "success"], [59.9, "success"], [60, "warning"], [84.9, "warning"], [85, "danger"], [100, "danger"]])("tones %s%% as %s", (percent, tone) => {
    expect(toneOf(percent)).toBe(tone);
  });

  it("shows the cores, idle share, disk and load figures", () => {
    render(<HostStrip host={host} />);
    const strip = screen.getByRole("region", { name: "Host" });
    // Each cell is its label, then its value, then its qualifier, so the text of the strip pins which value belongs to which label.
    for (const cell of [
      "CPU idle82.2%", "Disk read IOPS120", "Disk write IOPS80", "Disk read/s3 MiB/s", "Disk write/s512 KiB/s",
      "Cores8CPU % is of all cores", "Load1.50 2.25 3.001 / 5 / 15 min",
    ]) expect(strip).toHaveTextContent(cell);
    expect(within(strip).queryByText("telltale overhead")).not.toBeInTheDocument();
  });

  it("shows what the tick cost telltale itself", () => {
    render(<HostStrip host={host} overhead={{ cpuPercent: 4.25, tickMillis: 212.4 }} />);
    expect(screen.getByRole("region", { name: "Host" })).toHaveTextContent("telltale overhead4.3%CPU over 60s · 212 ms/tick");
  });

  it("shows dashes, not zero or a bar, for the first tick's CPU and disk figures", () => {
    const first: HostUsage = { ...host };
    delete first.cpuUserPercent;
    delete first.cpuSystemPercent;
    delete first.cpuIdlePercent;
    delete first.diskReadOps;
    delete first.diskWriteOps;
    delete first.diskReadBps;
    delete first.diskWriteBps;
    render(<HostStrip host={first} />);
    const strip = screen.getByRole("region", { name: "Host" });
    for (const label of ["CPU user", "CPU kernel"]) {
      expect(tile(strip, label)).toHaveTextContent(`${label}–`);
      expect(bar(tile(strip, label))).toBeNull();
    }
    for (const label of ["CPU idle", "Disk read IOPS", "Disk write IOPS", "Disk read/s", "Disk write/s"]) expect(strip).toHaveTextContent(`${label}–`);
  });
});
