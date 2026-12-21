import { useCallback, useEffect, useState } from "react";
import { ArrowRight, Globe, Network, Pencil, Plus, RefreshCw, Trash2 } from "lucide-react";
import { Link } from "react-router-dom";
import { toast } from "sonner";

import { getDashboardSummary, type DashboardSummary } from "@/api/dashboard";
import { getCaddyChangeStatus } from "@/api/caddy";
import {
  loadTransport,
  newRule,
  testTransport,
  refreshDDNS,
  saveTransport,
  type TransportRule,
  type TransportState,
} from "@/api/transport";
import { DeploymentPipeline } from "@/components/caddy/deployment-pipeline";
import { ProxyStatsCard } from "@/components/transport/proxy-stats";
import { PageHeader } from "@/components/page-header";
import { RuleDialog } from "@/components/transport/rule-dialog";
import { Button } from "@/components/ui/button";
import { Card, CardContent } from "@/components/ui/card";
import { Switch } from "@/components/ui/switch";

export default function TransportPage({ forward = false }: { forward?: boolean }) {
  const [summary, setSummary] = useState<DashboardSummary>();
  const [state, setState] = useState<TransportState>();
  const [dirty, setDirty] = useState(false);
  const [busy, setBusy] = useState(false);
  const [editing, setEditing] = useState<TransportRule>();
  const [error, setError] = useState("");
  const title = forward ? "正向代理" : "四层代理";
  const Icon = forward ? Globe : Network;
  const rules =
    state?.draft.rules.filter((rule) => (rule.protocol === "forward") === forward) ?? [];
  const ready = forward ? state?.modules.forward : state?.modules.layer4;
  const reload = useCallback(async () => {
    try {
      void getDashboardSummary()
        .then(setSummary)
        .catch(() => {
          setSummary(undefined);
          toast.error("读取代理统计失败");
        });
      const [next, status] = await Promise.all([loadTransport(), getCaddyChangeStatus()]);
      setState(next);
      setDirty(status.dirty);
      setError("");
    } catch (reason) {
      setError(reason instanceof Error ? reason.message : "读取失败");
    }
  }, []);
  useEffect(() => {
    void reload();
  }, [reload]);
  async function save(rule: TransportRule, remove = false) {
    if (!state || busy) return;
    setBusy(true);
    try {
      const remaining = state.draft.rules.filter((item) => item.id !== rule.id);
      const next = remove
        ? remaining
        : remaining.length === state.draft.rules.length
          ? [...remaining, rule]
          : state.draft.rules.map((item) => (item.id === rule.id ? rule : item));
      setState(await saveTransport({ revision: state.draft.revision, rules: next }));
      setEditing(undefined);
      toast.success("已保存草稿");
      await reload();
    } finally {
      setBusy(false);
    }
  }
  async function testRule(id: string) {
    setBusy(true);
    try {
      toast.info((await testTransport(id)).message);
    } catch (reason) {
      toast.error(reason instanceof Error ? reason.message : "连接测试失败");
    } finally {
      setBusy(false);
    }
  }
  async function refresh() {
    setBusy(true);
    try {
      setState(await refreshDDNS());
      toast.success("已刷新已发布的白名单");
    } catch (reason) {
      toast.error(reason instanceof Error ? reason.message : "刷新失败");
    } finally {
      setBusy(false);
    }
  }

  return (
    <div className="flex flex-col gap-4">
      <PageHeader
        title={title}
        description={
          forward
            ? "通过 Caddy Forward Proxy 管理出站访问、认证与目标限制。"
            : "转发 TCP 或 UDP 流量。相同 TCP 地址可按不同 SNI 域名分流。"
        }
        actions={
          <>
            <Button variant="outline" disabled={busy || !state} onClick={() => void refresh()}>
              <RefreshCw />
              刷新 DDNS
            </Button>
            <Button disabled={busy || !state} onClick={() => setEditing(newRule(forward))}>
              <Plus />
              新增{title}
            </Button>
          </>
        }
      />
      <ProxyStatsCard forward={forward} stats={forward ? summary?.forward : summary?.layer4} />
      {error && (
        <div role="alert" className="text-sm text-destructive">
          {error}{" "}
          <Button variant="outline" onClick={() => void reload()}>
            重试
          </Button>
        </div>
      )}
      {state &&
        (!ready ||
          (forward
            ? !state.modules.expression
            : !state.modules.ddns || !state.modules.listener)) && (
          <p className="rounded-lg border border-amber-500/40 bg-amber-500/5 p-3 text-sm">
            当前内核缺少{" "}
            {forward
              ? ready
                ? "expression"
                : "forward_proxy"
              : !ready
                ? "caddy-l4"
                : !state.modules.ddns
                  ? "remote_ip_list"
                  : "layer4 监听包装器"}
            ，可先保存草稿。发布前请到{" "}
            <Link className="underline" to="/caddy">
              Caddy
            </Link>{" "}
            更新或上传包含相应模块的内核。
          </p>
        )}
      {state && (
        <Card>
          <DeploymentPipeline key={state.draft.revision} dirty={dirty} onPublished={reload} />
          <CardContent className="pt-5">
            <div className="mb-4 flex items-center justify-between gap-3">
              <h2 className="flex items-center gap-2 font-semibold">
                代理规则
                <span className="text-sm font-normal text-muted-foreground">
                  共 {rules.length} 条
                </span>
              </h2>
              <Link className="text-sm text-primary hover:underline" to="/caddy">
                查看运行配置
              </Link>
            </div>
            {rules.length === 0 ? (
              <div className="flex flex-col items-center gap-2 rounded-lg border border-dashed py-12 text-center text-sm">
                <Icon className="mb-1 size-6 text-muted-foreground" />
                <p className="font-medium">尚未添加{title}</p>
                <p className="text-muted-foreground">新规则默认停用，发布前不会占用端口。</p>
              </div>
            ) : (
              <ul className="divide-y rounded-lg border">
                {rules.map((rule) => {
                  const status = state.status[rule.id];
                  const mode =
                    forward && rule.forward.registry
                      ? "HTTPS 仓库"
                      : forward
                        ? rule.terminate
                          ? "HTTPS"
                          : "HTTP"
                        : rule.terminate
                          ? "TLS 终止"
                          : rule.domains.length
                            ? "SNI 透传"
                            : rule.protocol.toUpperCase();
                  const summary =
                    forward && rule.forward.registry
                      ? [
                          ...(rule.forward.registries ?? []),
                          ...(rule.forward.destinations ?? []),
                        ].join(" · ")
                      : forward
                        ? rule.forward.upstream
                          ? "上级代理"
                          : "直接连接"
                        : rule.targets.join(" · ");
                  return (
                    <li key={rule.id} className="flex flex-wrap items-start gap-3 p-4">
                      <Switch
                        className="mt-0.5"
                        checked={rule.enabled}
                        disabled={busy}
                        aria-label={"启用 " + rule.name}
                        onCheckedChange={(enabled) =>
                          void save({ ...rule, enabled }).catch((reason) =>
                            toast.error(reason.message)
                          )
                        }
                      />
                      <div className="min-w-0 flex-1 space-y-2 text-sm">
                        <div className="flex flex-wrap items-center gap-2">
                          <strong className="break-all">{rule.name}</strong>
                          <span className="rounded bg-muted px-2 py-0.5 text-xs">{mode}</span>
                        </div>
                        <div className="flex flex-wrap items-center gap-2 break-all font-mono text-xs">
                          <span>{rule.listen}</span>
                          {rule.domains.length > 0 && (
                            <>
                              <ArrowRight className="size-3 text-muted-foreground" />
                              <span>{rule.domains.join(", ")}</span>
                            </>
                          )}
                          <ArrowRight className="size-3 text-muted-foreground" />
                          <span>{summary}</span>
                        </div>
                        <p className="break-all text-xs text-muted-foreground">
                          {forward && rule.forward.accounts.length + " 个账号 · "}
                          {rule.sources.length ? "来源 " + rule.sources.join(", ") : "不限来源"}
                        </p>
                        {rule.enabled && rule.forward.registry && (
                          <code className="block break-all text-xs">
                            {"https://" +
                              rule.domains[0] +
                              (rule.listen.endsWith(":443")
                                ? ""
                                : ":" + rule.listen.split(":").pop())}
                          </code>
                        )}
                        {status && (
                          <>
                            <p className="break-all text-xs text-muted-foreground">
                              上次解析 {new Date(status.updated).toLocaleString()} ·{" "}
                              {status.addresses.join(", ") || "无可用地址"}
                              {status.failed.length > 0 && (
                                <span className="text-destructive">
                                  {" "}
                                  · 解析失败 {status.failed.join(", ")}
                                </span>
                              )}
                            </p>
                            {Object.entries(status.last_success ?? {}).map(([host, last]) => (
                              <p key={host} className="text-xs text-muted-foreground">
                                {host} · 上次成功 {new Date(last).toLocaleString()}
                              </p>
                            ))}
                          </>
                        )}
                      </div>
                      <div className="flex gap-1">
                        <Button
                          variant="outline"
                          size="sm"
                          disabled={busy || dirty || !rule.enabled}
                          onClick={() => void testRule(rule.id)}
                        >
                          连接测试
                        </Button>
                        <Button
                          variant="ghost"
                          size="icon"
                          disabled={busy}
                          aria-label={"编辑 " + rule.name}
                          onClick={() => setEditing(rule)}
                        >
                          <Pencil />
                        </Button>
                        <Button
                          variant="ghost"
                          size="icon"
                          disabled={busy}
                          aria-label={"删除 " + rule.name}
                          onClick={() => {
                            if (window.confirm("从草稿删除“" + rule.name + "”？发布后生效。"))
                              void save(rule, true).catch((reason) => toast.error(reason.message));
                          }}
                        >
                          <Trash2 />
                        </Button>
                      </div>
                    </li>
                  );
                })}
              </ul>
            )}
            <p className="mt-4 text-xs text-muted-foreground">
              保存只更新草稿。发布会同时应用网站、四层和正向代理的全部待发布变更。
            </p>
          </CardContent>
        </Card>
      )}
      {editing && (
        <RuleDialog
          existing={rules.some((rule) => rule.id === editing.id)}
          registries={state?.registries}
          rule={editing}
          onClose={() => setEditing(undefined)}
          onSave={save}
        />
      )}
    </div>
  );
}
