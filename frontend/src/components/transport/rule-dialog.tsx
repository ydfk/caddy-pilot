import { useEffect, useState, type FormEvent } from "react";

import { listCertificates, type CertificateProfile } from "@/api/certificates";
import type { TransportRule } from "@/api/transport";
import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Textarea } from "@/components/ui/textarea";
import { SourceFields } from "./source-fields";
import { ForwardFields, readForward } from "./forward-fields";

type Props = {
  registries?: Record<string, string[]>;
  rule: TransportRule;
  existing: boolean;
  onClose: () => void;
  onSave: (rule: TransportRule) => Promise<void>;
};

export function RuleDialog({ rule, registries = {}, existing, onClose, onSave }: Props) {
  const [protocol, setProtocol] = useState(rule.protocol);
  const [terminate, setTerminate] = useState(rule.terminate);
  const [certificate, setCertificate] = useState(rule.certificate);
  const [profiles, setProfiles] = useState<CertificateProfile[]>([]);
  const [profileError, setProfileError] = useState(false);
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState("");
  const forward = protocol === "forward";
  const udp = protocol === "udp";
  const [registry, setRegistry] = useState(forward && !!rule.forward.registry);
  const [listen, setListen] = useState(rule.listen);
  const tls = (registry || terminate) && !udp;
  useEffect(() => {
    if (!tls) return;
    let active = true;
    listCertificates()
      .then((items) => {
        if (active) setProfiles(items.filter((item) => item.enabled));
      })
      .catch(() => {
        if (active) setProfileError(true);
      });
    return () => {
      active = false;
    };
  }, [tls]);

  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    const form = new FormData(event.currentTarget);
    const text = (field: string) => String(form.get(field) ?? "").trim();
    const list = (name: string) =>
      text(name)
        .split(/[\s,，]+/)
        .filter(Boolean);
    setSaving(true);
    setError("");
    try {
      await onSave({
        ...rule,
        name: text("name"),
        listen: text("listen"),
        protocol,
        enabled: form.has("enabled"),
        targets: list("targets"),
        domains: list("domains").map((name) => name.toLowerCase()),
        sources: form.getAll("source").map((value) => String(value).trim().toLowerCase()),
        disabled_sources: form
          .getAll("disabled_source")
          .map((value) => String(value).trim().toLowerCase()),
        refresh: Number(text("refresh") || 60),
        terminate: tls,
        certificate: tls ? certificate : "auto",
        cert_file: text("cert_file"),
        key_file: text("key_file"),
        forward: forward ? readForward(form) : rule.forward,
      });
    } catch (reason) {
      setError(reason instanceof Error ? reason.message : "保存失败");
    } finally {
      setSaving(false);
    }
  }

  return (
    <Dialog
      open
      onOpenChange={(open) => {
        if (!open && !saving) onClose();
      }}
    >
      <DialogContent className="flex max-h-[92dvh] max-w-2xl flex-col gap-0 overflow-hidden p-0">
        <DialogHeader className="border-b px-5 py-4 text-left">
          <DialogTitle>
            {existing ? "编辑" : "新增"}
            {forward ? "正向" : "四层"}代理
          </DialogTitle>
          <DialogDescription>保存到草稿后，需校验并发布才能生效。</DialogDescription>
        </DialogHeader>
        <form className="flex min-h-0 flex-col text-sm" onSubmit={submit}>
          <div className="grid min-h-0 gap-5 overflow-y-auto p-5 [&_label]:text-sm">
            {forward && (
              <label className="grid gap-1.5">
                代理模式
                <select
                  className="h-9 rounded-md border bg-background px-3"
                  value={registry ? "registry" : "advanced"}
                  onChange={(event) => {
                    const next = event.target.value === "registry";
                    setRegistry(next);
                    if (next) setListen(":443");
                    else if (listen === ":443") setListen("");
                  }}
                >
                  <option value="registry">HTTPS 仓库 · 仅 CONNECT</option>
                  <option value="advanced">通用 Forward Proxy · 独立端口</option>
                </select>
              </label>
            )}
            <div className="grid gap-3 sm:grid-cols-2">
              <label className="grid min-w-0 gap-1.5">
                规则名称
                <Input
                  name="name"
                  required
                  defaultValue={rule.name}
                  placeholder={forward ? "办公出口" : "邮件服务"}
                />
              </label>
              <label className="grid min-w-0 gap-1.5">
                监听地址
                <Input
                  name="listen"
                  required
                  value={listen}
                  onChange={(event) => setListen(event.target.value)}
                  placeholder={forward ? "127.0.0.1:3128" : ":8443"}
                />
              </label>
              <p className="text-xs text-muted-foreground sm:col-span-2">
                {registry || (!forward && !udp)
                  ? "填写 :443 可与网站共用 HTTPS 端口，须使用独立 SNI 域名。"
                  : "请使用独立空闲端口。"}{" "}
                容器需单独发布新增的 TCP 或 UDP 端口。
              </p>
            </div>
            {!forward && (
              <div className="grid gap-3">
                <div className="flex items-center gap-2">
                  协议
                  {(["tcp", "udp"] as const).map((item) => (
                    <Button
                      key={item}
                      type="button"
                      size="sm"
                      variant={protocol === item ? "default" : "outline"}
                      aria-pressed={protocol === item}
                      onClick={() => setProtocol(item)}
                    >
                      {item.toUpperCase()}
                    </Button>
                  ))}
                </div>
                <label className="grid gap-1.5">
                  上游地址（每行一个）
                  <Textarea
                    name="targets"
                    required
                    defaultValue={rule.targets.join("\n")}
                    placeholder="service.example.com:9000"
                  />
                </label>
              </div>
            )}
            {!udp && (
              <fieldset className="grid gap-3 border-t pt-4">
                <label className="grid gap-1.5">
                  {registry ? "专用代理域名" : forward ? "代理域名" : "SNI 域名"}
                  <Input
                    name="domains"
                    required={tls}
                    defaultValue={rule.domains.join(", ")}
                    placeholder={registry ? "drp.example.com" : "app.example.com, *.example.net"}
                  />
                </label>
                {!registry && (
                  <label className="flex items-center gap-2">
                    <input
                      type="checkbox"
                      checked={terminate}
                      onChange={(event) => setTerminate(event.target.checked)}
                    />
                    {forward ? "启用 HTTPS 代理" : "TLS 终止，向上游发送解密后的流量"}
                  </label>
                )}
                {!tls && (
                  <p className="text-xs text-muted-foreground">
                    {forward
                      ? "明文 HTTP 会暴露认证信息，仅限可信网络使用。"
                      : "填写 SNI 后按域名透传 TLS。留空则直接转发 TCP，独占此端口。"}
                  </p>
                )}
                {tls && (
                  <>
                    {forward && !registry && (
                      <label className="flex items-center gap-2">
                        <input name="http3" type="checkbox" defaultChecked={rule.forward.http3} />
                        启用 HTTP/3（还会监听同端口的 UDP）
                      </label>
                    )}
                    <label className="grid gap-1.5">
                      证书来源
                      <select
                        className="h-9 w-full rounded-md border bg-background px-3"
                        value={certificate}
                        onChange={(event) => setCertificate(event.target.value)}
                      >
                        <option value="auto">自动签发 · 独立域名</option>
                        <option value="reuse">复用已加载的网站证书</option>
                        <option value="file">指定证书与私钥文件</option>
                        {profiles.map((profile) => (
                          <option key={profile.id} value={profile.id}>
                            {profile.name} · {profile.subjects.join(", ")}
                          </option>
                        ))}
                      </select>
                    </label>
                    {profileError && <p role="alert">证书配置读取失败</p>}
                    {certificate === "auto" && (
                      <p className="text-xs text-muted-foreground">
                        域名须能通过 Caddy 完成验证。通配符请选择 DNS 证书配置或文件。
                      </p>
                    )}
                    {certificate === "reuse" && (
                      <p className="text-xs text-muted-foreground">
                        请确认已发布的网站证书覆盖所有域名，否则 TLS 握手会失败。
                      </p>
                    )}
                    {certificate === "file" && (
                      <div className="grid gap-3 sm:grid-cols-2">
                        <label className="grid min-w-0 gap-1.5">
                          证书路径
                          <Input
                            name="cert_file"
                            required
                            defaultValue={rule.cert_file}
                            placeholder="/certs/fullchain.pem"
                          />
                        </label>
                        <label className="grid min-w-0 gap-1.5">
                          私钥路径
                          <Input
                            name="key_file"
                            required
                            defaultValue={rule.key_file}
                            placeholder="/certs/key.pem"
                          />
                        </label>
                      </div>
                    )}
                  </>
                )}
              </fieldset>
            )}
            <SourceFields rule={rule} registry={registry} />
            {forward && (
              <ForwardFields
                key={String(registry)}
                registries={registries}
                options={{
                  ...rule.forward,
                  registry,
                  ports:
                    registry === !!rule.forward.registry
                      ? rule.forward.ports
                      : registry
                        ? [443]
                        : [],
                }}
              />
            )}
          </div>
          <footer className="grid gap-3 border-t px-5 py-4">
            {error && (
              <p className="text-destructive" role="alert">
                {error}
              </p>
            )}
            <div className="flex items-center gap-2">
              <label className="mr-auto flex items-center gap-2">
                <input name="enabled" type="checkbox" defaultChecked={rule.enabled} />
                启用规则
              </label>
              <Button type="button" variant="outline" onClick={onClose} disabled={saving}>
                取消
              </Button>
              <Button type="submit" disabled={saving}>
                {saving ? "保存中" : "保存草稿"}
              </Button>
            </div>
          </footer>
        </form>
      </DialogContent>
    </Dialog>
  );
}
