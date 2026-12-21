import { useState } from "react";
import { Plus, Trash2 } from "lucide-react";
import { toast } from "sonner";

import type { ForwardOptions } from "@/api/transport";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Textarea } from "@/components/ui/textarea";

export function readForward(form: FormData): ForwardOptions {
  const field = (name: string) => String(form.get(name) ?? "").trim();
  const passwords = form.getAll("password");
  return {
    registry: form.has("registry"),
    registries: form.getAll("registries").map(String),
    destinations: field("destinations")
      .toLowerCase()
      .split(/[\s,，]+/)
      .filter(Boolean),
    accounts: form.getAll("username").map((name, index) => ({
      username: String(name).trim(),
      password: String(passwords[index]),
    })),
    hide_ip: form.has("hide_ip"),
    http3: form.has("http3"),
    hide_via: form.has("hide_via"),
    probe: form.has("probe"),
    probe_domain: form.has("probe") ? field("probe_domain") : "",
    pac_path: field("pac_path"),
    insecure: form.has("insecure"),
    upstream: field("upstream"),
    dial_timeout: Number(field("dial_timeout")),
    max_idle: Number(field("max_idle")),
    per_host: Number(field("per_host")),
    ports: field("ports")
      .split(/[\s,，]+/)
      .filter(Boolean)
      .map(Number),
    acl: field("acl")
      .split("\n")
      .map((line) => line.trim())
      .filter(Boolean),
  };
}

export function ForwardFields({
  options,
  registries,
}: {
  options: ForwardOptions;
  registries: Record<string, string[]>;
}) {
  const [accounts, setAccounts] = useState(() =>
    options.accounts.map((account, index) => ({ key: index, username: account.username }))
  );
  const [probe, setProbe] = useState(options.probe);
  const [upstream, setUpstream] = useState(options.upstream);
  const [acl, setAcl] = useState(options.acl.join("\n"));
  async function importTargets(file: File, action: string) {
    if (file.size > 256 * 1024) return toast.error("请使用 256 KB 以内的文本文件");
    try {
      const lines = (await file.text())
        .split(/\r?\n/)
        .map((line) => line.split("#")[0].trim())
        .filter(Boolean);
      if (!lines.length) return toast.error("文件中没有目标地址");
      setAcl((previous) =>
        [previous.trim(), ...lines.map((target) => action + " " + target)]
          .filter(Boolean)
          .join("\n")
      );
    } catch {
      toast.error("无法读取目标列表");
    }
  }
  return (
    <>
      {options.registry && (
        <fieldset className="grid gap-3 border-t pt-4">
          <input type="hidden" name="registry" value="1" />
          <h3 className="font-semibold">允许访问的仓库</h3>
          <div className="grid grid-cols-2 gap-2 sm:grid-cols-3">
            {Object.keys(registries).map((name) => (
              <label className="flex items-center gap-2" key={name}>
                <input
                  name="registries"
                  value={name}
                  type="checkbox"
                  defaultChecked={options.registries?.includes(name)}
                />
                {name}
              </label>
            ))}
          </div>
          <details className="text-xs text-muted-foreground">
            <summary className="cursor-pointer">查看鉴权、仓库及分发域名</summary>
            {Object.entries(registries).map(([name, hosts]) => (
              <p className="mt-2 break-all" key={name}>
                <strong>{name}</strong> · {hosts.join(", ")}
              </p>
            ))}
          </details>
          <label className="grid gap-1.5">
            额外目标域名（每行一个，精确匹配）
            <Textarea
              name="destinations"
              defaultValue={options.destinations?.join("\n")}
              placeholder="registry.example.org"
            />
          </label>
          <p className="text-xs text-muted-foreground">
            默认仅允许 CONNECT 到 443。若仓库重定向到其他区域的分发域名，请核实后单独添加。
          </p>
        </fieldset>
      )}
      <fieldset className="grid gap-3 border-t pt-4">
        <div className="flex items-center justify-between">
          <h3 className="font-semibold">代理认证</h3>
          <Button
            type="button"
            variant="outline"
            size="sm"
            onClick={() =>
              setAccounts([
                ...accounts,
                { key: (accounts[accounts.length - 1]?.key ?? -1) + 1, username: "" },
              ])
            }
          >
            <Plus />
            添加账号
          </Button>
        </div>
        {accounts.map((account) => (
          <div key={account.key} className="grid grid-cols-[1fr_1fr_auto] gap-2">
            <Input
              aria-label="用户名"
              name="username"
              autoComplete="off"
              placeholder="用户名"
              required
              defaultValue={account.username}
            />
            <Input
              aria-label="代理密码"
              name="password"
              autoComplete="new-password"
              type="password"
              required={!account.username}
              placeholder={account.username ? "留空保留原密码" : "密码"}
            />
            <Button
              type="button"
              size="icon"
              variant="ghost"
              aria-label="移除账号"
              onClick={() => setAccounts(accounts.filter((item) => item.key !== account.key))}
            >
              <Trash2 />
            </Button>
          </div>
        ))}
        <p className="text-xs text-muted-foreground">
          {accounts.length
            ? "账号改名后需重新输入密码。"
            : "未设置账号时，仅允许通过来源白名单访问。请勿放行所有地址。"}
        </p>
        <label className="grid gap-1.5">
          允许的目标端口
          <Input
            name="ports"
            placeholder={options.registry ? "留空仅允许 443" : "80, 443 · 留空允许所有端口"}
            defaultValue={options.ports.join(", ")}
          />
        </label>
        {!options.registry && (
          <>
            <label className="grid gap-1.5">
              目标 ACL
              <Textarea
                name="acl"
                className="font-mono"
                value={acl}
                onChange={(event) => setAcl(event.target.value)}
                placeholder={"allow *.example.com\ndeny all"}
              />
            </label>
            <div className="flex flex-wrap gap-2">
              {["allow", "deny"].map((action) => (
                <label
                  key={action}
                  className="cursor-pointer rounded-md border px-3 py-1.5 focus-within:ring-2 focus-within:ring-ring"
                >
                  {action === "allow" ? "导入允许列表" : "导入拒绝列表"}
                  <input
                    className="sr-only"
                    type="file"
                    accept=".txt,text/plain"
                    onChange={(event) => {
                      const file = event.target.files?.[0];
                      if (file) void importTargets(file, action);
                      event.target.value = "";
                    }}
                  />
                </label>
              ))}
            </div>
            <p className="text-xs text-muted-foreground">
              按顺序匹配域名、IP、CIDR 或
              all。文本文件每行一个目标，导入后追加到末尾。仅放行指定目标时，最后一行写 deny all。
            </p>
          </>
        )}
      </fieldset>
      <fieldset className="grid gap-3 border-t pt-4">
        <h3 className="font-semibold">代理行为</h3>
        <div className="flex flex-wrap gap-x-5 gap-y-2">
          <label>
            <input type="checkbox" name="hide_ip" defaultChecked={options.hide_ip} /> 隐藏来源 IP
          </label>
          <label>
            <input type="checkbox" name="hide_via" defaultChecked={options.hide_via} /> 隐藏 Via
          </label>
          {!options.registry && (
            <label>
              <input
                type="checkbox"
                name="probe"
                checked={probe}
                onChange={(event) => setProbe(event.target.checked)}
              />{" "}
              探测防护
            </label>
          )}
        </div>
        {!options.registry && (
          <>
            {probe && (
              <label className="grid gap-1.5">
                探测防护域名（可选）
                <Input
                  name="probe_domain"
                  type="password"
                  autoComplete="new-password"
                  defaultValue={options.probe_domain}
                  placeholder="需要代理账号"
                />
              </label>
            )}
            <label className="grid gap-1.5">
              PAC 文件路径
              <Input
                name="pac_path"
                defaultValue={options.pac_path}
                placeholder="/proxy.pac · 留空关闭"
              />
            </label>
            <label className="grid gap-1.5">
              上级代理 URL
              <Input
                name="upstream"
                type="password"
                autoComplete="new-password"
                value={upstream}
                onChange={(event) => setUpstream(event.target.value)}
                placeholder="https://proxy.example.com:8443"
              />
            </label>
            {upstream && (
              <>
                <p className="text-xs text-amber-700 dark:text-amber-400">
                  上级代理接管目标检查，请清空本地 ACL 和端口限制。已保存的地址会隐藏，清空可取消。
                </p>
                <label>
                  <input name="insecure" type="checkbox" defaultChecked={options.insecure} />{" "}
                  允许非加密上级连接（有凭据泄露风险）
                </label>
              </>
            )}
          </>
        )}
        <div className="grid gap-3 sm:grid-cols-3">
          <label className="grid gap-1.5">
            拨号超时（秒）
            <Input
              name="dial_timeout"
              type="number"
              min="0"
              max="86400"
              defaultValue={options.dial_timeout}
            />
          </label>
          <label className="grid gap-1.5">
            空闲连接总数
            <Input name="max_idle" type="number" min="-1" defaultValue={options.max_idle} />
          </label>
          <label className="grid gap-1.5">
            每主机空闲连接
            <Input name="per_host" type="number" min="0" defaultValue={options.per_host} />
          </label>
        </div>
        <p className="text-xs text-muted-foreground">
          0 使用模块默认值，空闲连接总数填 -1 表示不限。
        </p>
      </fieldset>
    </>
  );
}
