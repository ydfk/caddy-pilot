import { Link } from "react-router-dom";
import { Globe, Network, ScrollText } from "lucide-react";
import type { ProxyStats } from "@/api/dashboard";
import { Card } from "@/components/ui/card";

export function ProxyStatsCard({ forward, stats }: { forward: boolean; stats?: ProxyStats }) {
  const Icon = forward ? Globe : Network;
  const source = forward ? "forward" : "layer4";
  const metrics = [
    ["启用规则", stats ? stats.enabled + " / " + stats.total : "—"],
    [forward ? "请求次数" : "上游拨号", stats?.count_24h.toLocaleString() ?? "—"],
    [forward ? "4xx / 5xx" : "拨号失败", stats?.failed_24h.toLocaleString() ?? "—"],
  ];
  return (
    <Card className="flex flex-col gap-4 p-5">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="flex items-center gap-2">
          <Icon className="size-4 text-primary" />
          <h2 className="font-semibold">{forward ? "正向代理" : "四层代理"}</h2>
          <span className="text-xs text-muted-foreground">近 24 小时</span>
        </div>
        <Link
          to={"/logs?source=" + source}
          className="inline-flex items-center gap-1 text-sm text-primary hover:underline"
        >
          <ScrollText className="size-4" />
          查看日志
        </Link>
      </div>
      <dl className="grid grid-cols-3 divide-x">
        {metrics.map(([label, value], index) => (
          <div key={label} className="px-3 first:pl-0 sm:px-5">
            <dt className="text-xs text-muted-foreground">{label}</dt>
            <dd
              className={
                "mt-1 text-xl font-semibold tabular-nums " +
                (index === 2 && stats?.failed_24h ? "text-destructive" : "")
              }
            >
              {value}
            </dd>
          </div>
        ))}
      </dl>
    </Card>
  );
}
