import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { MemoryRouter } from "react-router-dom";
import { afterAll, beforeAll, expect, test, vi } from "vitest";

import { SiteForm } from "./site-form";
import {
  defaultSiteValues,
  formValuesFromSite,
  payloadFromForm,
  siteFormSchema,
  type SiteFormValues,
} from "./site-form-data";

beforeAll(() => {
  vi.stubGlobal(
    "ResizeObserver",
    class {
      observe() {}
      unobserve() {}
      disconnect() {}
    }
  );
});
afterAll(() => {
  vi.unstubAllGlobals();
});

function renderForm(overrides: Partial<SiteFormValues> = {}) {
  const onSave = vi
    .fn<(values: SiteFormValues, publish: boolean) => Promise<void>>()
    .mockResolvedValue(undefined);
  render(
    <MemoryRouter>
      <SiteForm
        mode="new"
        values={{ ...defaultSiteValues, domains: ["hub.example.com"], ...overrides }}
        pending={false}
        previewing={false}
        credentials={[]}
        certificates={[]}
        dnsProviders={[]}
        onCreateCertificate={vi.fn()}
        onCreateDNSProvider={vi.fn()}
        onCreateCredential={vi.fn()}
        onSave={onSave}
        onPreview={vi.fn()}
      />
    </MemoryRouter>
  );
  fireEvent.click(screen.getByRole("button", { name: /代理规则/ }));
  return onSave;
}

test("镜像仓库预设允许改写 Host，保存并重新打开保留拦截、超时和证书路径", async () => {
  const save = renderForm({
    certificateType: "file",
    certificateFile: "/ssl/full.pem",
    keyFile: "/ssl/key.pem",
  });
  fireEvent.click(screen.getByText("套用镜像仓库"));
  fireEvent.change(screen.getByLabelText("上游 Host"), { target: { value: "ghcr.io" } });
  fireEvent.click(screen.getByRole("button", { name: "保存" }));
  await waitFor(() => expect(save).toHaveBeenCalledOnce());
  const payload = payloadFromForm(save.mock.calls[0][0]);
  expect(payload).toMatchObject({
    upstreams: ["127.0.0.1:50000"],
    enable_https: true,
    force_https: false,
    certificate_type: "file",
    request_headers: { Host: "ghcr.io" },
    proxy_options: {
      blocked_prefixes: ["/-/"],
      stream: true,
      read_seconds: 600,
      write_seconds: 600,
      dial_seconds: 600,
      certificate_file: "/ssl/full.pem",
      key_file: "/ssl/key.pem",
    },
  });
  const reopened = formValuesFromSite(
    { ...payload, id: "1", created_at: "", updated_at: "" },
    false
  );
  expect(payloadFromForm(reopened).proxy_options).toEqual(payload.proxy_options);
});

test("管理端预设保留已有上游并阻止无账号保存", async () => {
  const save = renderForm({ upstreams: ["localhost:9000"] });
  fireEvent.click(screen.getByText("套用管理端"));
  fireEvent.click(screen.getByRole("button", { name: "保存" }));
  expect(await screen.findByText(/启用 Basic Auth 后请至少选择一个密码本账号/)).toBeInTheDocument();
  expect(save).not.toHaveBeenCalled();
  expect(screen.getByDisplayValue("localhost:9000")).toBeInTheDocument();
});

test("引用系统域名证书时不提交独立 DNS 账号", () => {
  const values = {
    ...defaultSiteValues,
    domains: ["single.example.com"],
    upstreams: ["localhost:8000"],
    certificateType: "profile" as const,
    certificateProfileID: "profile-id",
    acmeChallengeType: "dns" as const,
  };
  expect(siteFormSchema.safeParse(values).success).toBe(true);
  expect(payloadFromForm(values)).toMatchObject({
    certificate_profile_id: "profile-id",
    certificate_type: "single",
    dns_provider_id: undefined,
  });
  expect(siteFormSchema.safeParse({ ...values, blockedPrefixes: "bad/*" }).success).toBe(false);
  expect(siteFormSchema.safeParse({ ...values, certificateType: "file" }).success).toBe(false);
});
