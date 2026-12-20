import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterAll, beforeAll, expect, test, vi } from "vitest";

import { DNSProviderDialog } from "./dns-provider-dialog";

beforeAll(() => {
  vi.stubGlobal(
    "ResizeObserver",
    class {
      observe() {}
      unobserve() {}
      disconnect() {}
    }
  );
  HTMLElement.prototype.scrollIntoView = vi.fn();
});

afterAll(() => {
  vi.unstubAllGlobals();
  Reflect.deleteProperty(HTMLElement.prototype, "scrollIntoView");
});

test("切换到 Cloudflare 后只提交 Token，不携带阿里云字段", async () => {
  const onSave = vi.fn().mockResolvedValue(undefined);
  render(<DNSProviderDialog trigger={<button>新增</button>} onSave={onSave} />);
  fireEvent.click(screen.getByText("新增"));
  fireEvent.change(screen.getByLabelText("名称"), { target: { value: "示例" } });
  fireEvent.change(screen.getByLabelText("AccessKey ID"), { target: { value: "test" } });
  fireEvent.keyDown(screen.getByRole("combobox"), { key: "ArrowDown" });
  const option = await screen.findByRole("option", { name: "Cloudflare" });
  fireEvent.keyDown(option, { key: "Enter" });
  const input = await screen.findByLabelText("API Token");
  expect(input).toHaveAttribute("type", "password");
  expect(input).toBeRequired();
  expect(screen.queryByLabelText("Region ID")).toBeNull();
  const token = "a".repeat(40);
  fireEvent.change(input, { target: { value: token } });
  fireEvent.click(screen.getByRole("button", { name: "保存" }));
  await waitFor(() =>
    expect(onSave).toHaveBeenCalledWith({
      name: "示例",
      provider_type: "cloudflare",
      api_token: token,
      enabled: true,
    })
  );
});

test("编辑 Cloudflare 账号时锁定服务商并允许保留原 Token", async () => {
  const onSave = vi.fn().mockResolvedValue(undefined);
  render(
    <DNSProviderDialog
      trigger={<button>编辑</button>}
      provider={{
        id: "cf",
        name: "示例",
        provider_type: "cloudflare",
        enabled: true,
        access_key_id_hint: "",
        region_id: "",
        created_at: "",
        updated_at: "",
      }}
      onSave={onSave}
    />
  );
  fireEvent.click(screen.getByText("编辑"));
  expect(screen.getByRole("combobox")).toBeDisabled();
  expect(screen.getByLabelText("API Token")).not.toBeRequired();
  fireEvent.click(screen.getByRole("button", { name: "保存" }));
  await waitFor(() =>
    expect(onSave).toHaveBeenCalledWith(
      expect.objectContaining({ provider_type: "cloudflare", api_token: "" })
    )
  );
});
