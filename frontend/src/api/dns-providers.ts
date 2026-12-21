import { APIError, apiRequest } from "./client";

export const dnsProviderNames = {
  alidns: "阿里云 DNS",
  cloudflare: "Cloudflare",
} as const;

export type DNSProviderType = keyof typeof dnsProviderNames;

export type DNSProvider = {
  runtime_pending?: boolean;
  id: string;
  name: string;
  provider_type: DNSProviderType;
  access_key_id_hint: string;
  region_id: string;
  enabled: boolean;
  created_at: string;
  updated_at: string;
};

export type DNSProviderPayload = {
  name: string;
  enabled: boolean;
} & (
  | { provider_type: "alidns"; access_key_id: string; access_key_secret: string; region_id: string }
  | { provider_type: "cloudflare"; api_token: string }
);

export const listDNSProviders = () => apiRequest<DNSProvider[]>("/api/dns-providers");
export const createDNSProvider = (payload: DNSProviderPayload) =>
  apiRequest<DNSProvider>("/api/dns-providers", { method: "POST", body: JSON.stringify(payload) });
export async function updateDNSProvider(id: string, payload: DNSProviderPayload) {
  const saved = await apiRequest<DNSProvider>(`/api/dns-providers/${id}`, {
    method: "PUT",
    body: JSON.stringify(payload),
  });
  if (saved.runtime_pending) await waitForDNSRuntime();
  return saved;
}

// Caddy 重启时管理入口会短暂离线，只轮询状态，不重复提交凭据。
async function waitForDNSRuntime() {
  for (let attempt = 0; attempt < 90; attempt++) {
    await new Promise((resolve) => window.setTimeout(resolve, 500));
    const status = await apiRequest<{ pending: boolean; error?: string }>(
      "/api/dns-providers/runtime"
    ).catch((error) => {
      if (error instanceof APIError && error.status < 500) throw error;
      return undefined;
    });
    if (status?.error) throw new Error(status.error);
    if (status && !status.pending) return;
  }
  throw new Error("未能确认 DNS 凭据是否生效，请检查 Caddy 运行状态");
}

export async function afterDNSReady<T>(action: () => Promise<T>) {
  try {
    return await action();
  } catch (error) {
    if (
      !(error instanceof APIError) ||
      error.status !== 409 ||
      !error.message.includes("正在应用 DNS 凭据")
    )
      throw error;
    await waitForDNSRuntime();
    return action();
  }
}
export const deleteDNSProvider = (id: string) =>
  apiRequest<void>(`/api/dns-providers/${id}`, { method: "DELETE" });
