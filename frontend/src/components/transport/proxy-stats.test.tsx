import { render, screen } from "@testing-library/react";
import { MemoryRouter } from "react-router-dom";
import { expect, it } from "vitest";
import { ProxyStatsCard } from "./proxy-stats";

it.each([
  [true, "请求次数", "forward"],
  [false, "上游拨号", "layer4"],
] as const)("展示代理统计并链接到对应日志 %s", (forward, label, source) => {
  render(
    <MemoryRouter>
      <ProxyStatsCard
        forward={forward}
        stats={{ total: 4, enabled: 3, count_24h: 120, failed_24h: 2 }}
      />
    </MemoryRouter>
  );
  expect(screen.getByText(label)).toBeTruthy();
  expect(screen.getByText("3 / 4")).toBeTruthy();
  expect(screen.getByText("120")).toBeTruthy();
  expect(screen.getByText("2")).toBeTruthy();
  expect(screen.getByRole("link", { name: "查看日志" }).getAttribute("href")).toBe(
    "/logs?source=" + source
  );
});
