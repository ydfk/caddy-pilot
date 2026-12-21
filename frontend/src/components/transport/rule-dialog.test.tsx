import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, it, expect, vi } from "vitest";

import { newRule } from "@/api/transport";
import { RuleDialog } from "./rule-dialog";

vi.mock("@/api/certificates", () => ({ listCertificates: vi.fn().mockResolvedValue([]) }));

describe("代理草稿", () => {
  it("切换 UDP 时不会发送隐藏的 TLS 和 SNI 设置", async () => {
    const user = userEvent.setup();
    const onSave = vi.fn().mockResolvedValue(undefined);
    const rule = {
      ...newRule(false),
      listen: ":8443",
      name: "测试",
      domains: ["test.example.com"],
      terminate: true,
      targets: ["service.example.com:9000"],
      sources: ["home.example.com"],
    };
    render(<RuleDialog rule={rule} existing onClose={vi.fn()} onSave={onSave} />);
    await user.click(screen.getByRole("button", { name: "UDP" }));
    expect(screen.queryByLabelText("SNI 域名")).toBeNull();
    await user.click(screen.getByRole("button", { name: "保存草稿" }));
    await waitFor(() =>
      expect(onSave).toHaveBeenCalledWith(
        expect.objectContaining({
          protocol: "udp",
          terminate: false,
          domains: [],
          sources: ["home.example.com"],
          enabled: false,
        })
      )
    );
  });
  it("仓库代理默认共用 443，按行独立保存启停的来源", async () => {
    const user = userEvent.setup();
    const onSave = vi.fn().mockResolvedValue(undefined);
    const rule = {
      ...newRule(true),
      name: "仓库",
      domains: ["drp.example.test"],
      sources: ["home.example.test", "8.8.8.8"],
    };
    render(
      <RuleDialog
        rule={rule}
        registries={{ "Docker Hub": ["auth.docker.io"], GHCR: ["ghcr.io"] }}
        existing={false}
        onClose={vi.fn()}
        onSave={onSave}
      />
    );
    expect(screen.queryByLabelText("上级代理 URL")).toBeNull();
    await user.click(screen.getByLabelText("GHCR"));
    await user.click(screen.getByLabelText("启用来源 1"));
    await user.click(screen.getByRole("button", { name: "保存草稿" }));
    await waitFor(() =>
      expect(onSave).toHaveBeenCalledWith(
        expect.objectContaining({
          listen: ":443",
          terminate: true,
          sources: ["8.8.8.8"],
          disabled_sources: ["home.example.test"],
          forward: expect.objectContaining({
            registry: true,
            registries: ["Docker Hub", "GHCR"],
            ports: [443],
            accounts: [],
          }),
        })
      )
    );
  });
  it("可同时配置代理账号、端口、ACL 和 PAC", async () => {
    const user = userEvent.setup();
    const onSave = vi.fn().mockResolvedValue(undefined);
    const rule = {
      ...newRule(true),
      forward: { ...newRule(true).forward, registry: false, ports: [] },
      name: "测试",
      listen: ":3128",
      domains: ["proxy.example.com"],
    };
    render(<RuleDialog rule={rule} existing={false} onClose={vi.fn()} onSave={onSave} />);
    await user.click(screen.getByRole("button", { name: "添加账号" }));
    await user.type(screen.getByLabelText("用户名"), "demo");
    await user.type(screen.getByLabelText("代理密码"), "test-only");
    await user.type(screen.getByLabelText("允许的目标端口"), "80, 443");
    await user.type(screen.getByLabelText("目标 ACL"), "allow example.com{enter}deny all");
    await user.type(screen.getByLabelText("PAC 文件路径"), "/proxy.pac");
    await user.click(screen.getByRole("button", { name: "保存草稿" }));
    await waitFor(() =>
      expect(onSave).toHaveBeenCalledWith(
        expect.objectContaining({
          terminate: true,
          forward: expect.objectContaining({
            ports: [80, 443],
            acl: ["allow example.com", "deny all"],
            pac_path: "/proxy.pac",
            accounts: [{ username: "demo", password: "test-only" }],
          }),
        })
      )
    );
  });
});
