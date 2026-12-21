import { apiRequest } from "./client";

export type ForwardOptions = {
  registry?: boolean;
  registries?: string[];
  destinations?: string[];
  http3: boolean;
  accounts: { username: string; password: string }[];
  hide_ip: boolean;
  hide_via: boolean;
  pac_path: string;
  probe: boolean;
  probe_domain: string;
  dial_timeout: number;
  max_idle: number;
  per_host: number;
  upstream: string;
  insecure: boolean;
  ports: number[];
  acl: string[];
};

export type TransportRule = {
  id: string;
  name: string;
  enabled: boolean;
  listen: string;
  protocol: "tcp" | "udp" | "forward";
  domains: string[];
  targets: string[];
  sources: string[];
  disabled_sources?: string[];
  refresh: number;
  terminate: boolean;
  certificate: string;
  cert_file: string;
  key_file: string;
  forward: ForwardOptions;
};

export type TransportDraft = { revision: string; rules: TransportRule[] };
export type TransportState = {
  draft: TransportDraft;
  registries: Record<string, string[]>;
  modules: {
    expression: boolean;
    listener: boolean;
    layer4: boolean;
    forward: boolean;
    ddns: boolean;
  };
  status: Record<
    string,
    { updated: string; last_success: Record<string, string>; addresses: string[]; failed: string[] }
  >;
};

const path = "/api/caddy/transport";
export const loadTransport = () => apiRequest<TransportState>(path);
export const saveTransport = (draft: TransportDraft) =>
  apiRequest<TransportState>(path, { method: "PUT", body: JSON.stringify(draft) });
export const refreshDDNS = () => apiRequest<TransportState>(path + "/refresh", { method: "POST" });

export const testTransport = (id: string) =>
  apiRequest<{ message: string }>(path + "/test", { method: "POST", body: JSON.stringify({ id }) });

export function newRule(forward: boolean): TransportRule {
  return {
    id: Array.from(crypto.getRandomValues(new Uint8Array(16)), (n) =>
      n.toString(16).padStart(2, "0")
    ).join(""),
    name: "",
    enabled: false,
    listen: forward ? ":443" : "",
    protocol: forward ? "forward" : "tcp",
    domains: [],
    targets: [],
    sources: [],
    refresh: 60,
    terminate: forward,
    certificate: "auto",
    cert_file: "",
    key_file: "",
    forward: {
      registry: forward,
      registries: forward ? ["Docker Hub"] : [],
      http3: false,
      accounts: [],
      hide_ip: true,
      hide_via: true,
      pac_path: "",
      probe: false,
      probe_domain: "",
      dial_timeout: 30,
      max_idle: 50,
      per_host: 2,
      upstream: "",
      insecure: false,
      ports: forward ? [443] : [],
      acl: [],
    },
  };
}
