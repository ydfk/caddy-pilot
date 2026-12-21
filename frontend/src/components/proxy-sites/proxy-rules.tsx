import { useState } from "react";
import { ChevronDown, Container, ShieldCheck } from "lucide-react";
import { type UseFormReturn } from "react-hook-form";

import { Button } from "@/components/ui/button";
import { Field, FieldDescription, FieldError, FieldLabel } from "@/components/ui/field";
import { Input } from "@/components/ui/input";
import { Switch } from "@/components/ui/switch";
import { Textarea } from "@/components/ui/textarea";
import type { SiteFormValues } from "./site-form-data";

const registryHosts = [
  "docker.io",
  "ghcr.io",
  "gcr.io",
  "k8s.gcr.io",
  "registry.k8s.io",
  "quay.io",
  "mcr.microsoft.com",
  "docker.elastic.co",
  "nvcr.io",
];
const headers = [
  ["Host", "上游 Host", "保持原始域名"],
  ["Origin", "Origin", "保持原始来源"],
  ["X-Real-IP", "X-Real-IP", "例如 {http.request.remote.host}"],
  ["X-Forwarded-Ssl", "X-Forwarded-Ssl", "例如 on"],
  ["X-Nginx-Proxy", "X-Nginx-Proxy", "例如 true"],
] as const;

export function ProxyRules({ form }: { form: UseFormReturn<SiteFormValues> }) {
  const [expanded, setExpanded] = useState(false);
  const values = form.watch();
  const { errors } = form.formState;
  const proxy = values.siteType !== "static";
  const open =
    expanded ||
    Boolean(
      errors.blockedPrefixes ||
      errors.readSeconds ||
      errors.writeSeconds ||
      errors.dialSeconds ||
      errors.realm
    );
  let parsed: Record<string, string> | undefined;
  try {
    parsed = JSON.parse(values.requestHeaders) as Record<string, string>;
  } catch {
    parsed = undefined;
  }
  function updateHeaders(changes: Record<string, string>) {
    if (!parsed) return;
    const next = { ...parsed };
    for (const [name, value] of Object.entries(changes)) {
      for (const key of Object.keys(next))
        if (key.toLowerCase() === name.toLowerCase()) delete next[key];
      if (value) next[name] = value;
    }
    form.setValue("requestHeaders", JSON.stringify(next, null, 2), {
      shouldDirty: true,
      shouldValidate: true,
    });
  }
  function preset(admin: boolean) {
    const apply = { shouldDirty: true };
    if (!values.upstreams.some((host) => host.trim()))
      form.setValue("upstreams", [admin ? "127.0.0.1:30080" : "127.0.0.1:50000"], apply);
    form.setValue("enableHTTPS", true, apply);
    form.setValue("forceHTTPS", admin, apply);
    form.setValue("redirect301", admin, apply);
    form.setValue("stream", true, apply);
    form.setValue("dialSeconds", admin ? 60 : 600, apply);
    form.setValue("readSeconds", 600, apply);
    form.setValue("writeSeconds", 600, apply);
    form.setValue("enableGzip", false, apply);
    if (admin) {
      form.setValue("basicAuthEnabled", true, apply);
      form.setValue("realm", "Docker Proxy Admin", apply);
    } else if (!values.blockedPrefixes.split("\n").includes("/-/")) {
      form.setValue(
        "blockedPrefixes",
        [values.blockedPrefixes, "/-/"].filter(Boolean).join("\n"),
        apply
      );
    }
    updateHeaders({
      Host: admin ? "{http.request.host}" : "docker.io",
      Origin: admin ? "{http.request.scheme}://{http.request.host}" : "",
      "X-Real-IP": "{http.request.remote.host}",
      "X-Forwarded-Ssl": admin ? "on" : "",
      "X-Nginx-Proxy": admin ? "" : "true",
    });
  }
  const summary = [
    parsed?.Host,
    values.stream ? "流式传输" : "",
    values.blockedPrefixes ? "路径拦截" : "",
    values.dialSeconds || values.readSeconds || values.writeSeconds ? "自定义超时" : "",
  ]
    .filter(Boolean)
    .join(" · ");
  return (
    <div className="rounded-lg border">
      <button
        type="button"
        aria-expanded={open}
        aria-controls="proxy-rules"
        onClick={() => setExpanded(!expanded)}
        className="flex w-full items-center gap-3 rounded-lg px-4 py-3 text-left text-sm font-medium hover:bg-muted/40"
      >
        <span className="shrink-0">代理规则</span>
        <span className="flex-1 truncate text-xs font-normal text-muted-foreground">
          {summary || (proxy ? "镜像仓库、管理端预设与路径拦截" : "访问路径与跳转")}
        </span>
        <ChevronDown className={open ? "size-4 rotate-180" : "size-4"} />
      </button>
      <div id="proxy-rules" className="space-y-4 border-t p-4" hidden={!open}>
        {proxy && (
          <>
            <div className="flex flex-wrap gap-2">
              <Button
                type="button"
                size="sm"
                variant="outline"
                disabled={!parsed}
                onClick={() => preset(false)}
              >
                <Container />
                套用镜像仓库
              </Button>
              <Button
                type="button"
                size="sm"
                variant="outline"
                disabled={!parsed}
                onClick={() => preset(true)}
              >
                <ShieldCheck />
                套用管理端
              </Button>
            </div>
            <FieldDescription>
              镜像仓库同时开放 HTTP 和 HTTPS，默认拦截 /-/。管理端强制
              HTTPS，需在下方选择密码本账号。预设会替换转发头与超时，保留已填上游和已有访问限制。
            </FieldDescription>
            {parsed ? (
              <div className="grid gap-3 md:grid-cols-2">
                {headers.map(([key, label, placeholder]) => (
                  <Field key={key}>
                    <FieldLabel htmlFor={"proxy-" + key}>{label}</FieldLabel>
                    <Input
                      id={"proxy-" + key}
                      list={key === "Host" ? "registry-hosts" : undefined}
                      placeholder={placeholder}
                      value={
                        Object.entries(parsed ?? {}).find(
                          ([name]) => name.toLowerCase() === key.toLowerCase()
                        )?.[1] ?? ""
                      }
                      onChange={(event) => updateHeaders({ [key]: event.target.value })}
                    />
                  </Field>
                ))}
                <datalist id="registry-hosts">
                  {registryHosts.map((host) => (
                    <option key={host} value={host} />
                  ))}
                </datalist>
              </div>
            ) : (
              <p className="text-sm text-destructive">请先修正高级配置中的请求头 JSON。</p>
            )}
            <div className="grid gap-3 sm:grid-cols-3">
              {(
                [
                  ["dialSeconds", "连接"],
                  ["readSeconds", "读取"],
                  ["writeSeconds", "发送"],
                ] as const
              ).map(([name, label]) => (
                <Field key={name}>
                  <FieldLabel htmlFor={name}>{label}超时（秒）</FieldLabel>
                  <Input
                    id={name}
                    type="number"
                    min="0"
                    max="86400"
                    {...form.register(name, { setValueAs: (value) => Number(value) })}
                  />
                  <FieldError errors={[errors[name]]} />
                </Field>
              ))}
            </div>
            <FieldDescription>
              0 使用 Caddy 默认超时。流式传输会立即把上游响应转给客户端。
            </FieldDescription>
            <Field orientation="horizontal">
              <Switch
                id="stream"
                checked={values.stream}
                onCheckedChange={(value) => form.setValue("stream", value, { shouldDirty: true })}
              />
              <FieldLabel htmlFor="stream">流式传输</FieldLabel>
            </Field>
          </>
        )}
        <Field>
          <FieldLabel htmlFor="blockedPrefixes">返回 404 的路径前缀</FieldLabel>
          <Textarea
            id="blockedPrefixes"
            rows={2}
            placeholder="每行一个，例如 /-/"
            {...form.register("blockedPrefixes")}
          />
          <FieldError errors={[errors.blockedPrefixes]} />
        </Field>
        {values.enableHTTPS && values.forceHTTPS && (
          <Field orientation="horizontal">
            <Switch
              id="redirect301"
              checked={values.redirect301}
              onCheckedChange={(value) =>
                form.setValue("redirect301", value, { shouldDirty: true })
              }
            />
            <FieldLabel htmlFor="redirect301">使用 301 跳转（默认 308）</FieldLabel>
          </Field>
        )}
        {values.basicAuthEnabled && (
          <Field>
            <FieldLabel htmlFor="realm">Basic Auth 认证区域</FieldLabel>
            <Input id="realm" {...form.register("realm")} />
            <FieldError errors={[errors.realm]} />
          </Field>
        )}
      </div>
    </div>
  );
}
