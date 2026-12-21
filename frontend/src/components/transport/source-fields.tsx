import { useState } from "react";
import { Plus, Trash2 } from "lucide-react";
import type { TransportRule } from "@/api/transport";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";

export function SourceFields({ rule, registry }: { rule: TransportRule; registry: boolean }) {
  const [rows, setRows] = useState(() => [
    ...rule.sources.map((value) => ({ value, enabled: true })),
    ...(rule.disabled_sources ?? []).map((value) => ({ value, enabled: false })),
  ]);
  return (
    <fieldset className="grid gap-3 border-t pt-4">
      <div className="flex items-center justify-between">
        <h3 className="font-semibold">来源白名单</h3>
        <Button
          type="button"
          size="sm"
          variant="outline"
          onClick={() => setRows([...rows, { enabled: true, value: "" }])}
        >
          <Plus />
          添加来源
        </Button>
      </div>
      {rows.map(({ value, enabled }, index) => (
        <div key={index} className="flex items-center gap-2">
          <input
            type="checkbox"
            aria-label={"启用来源 " + (index + 1)}
            checked={enabled}
            onChange={() =>
              setRows(rows.map((item, i) => (index === i ? { ...item, enabled: !enabled } : item)))
            }
          />
          <Input
            aria-label={"来源 " + (index + 1)}
            name={enabled ? "source" : "disabled_source"}
            value={value}
            onChange={(event) =>
              setRows(
                rows.map((item, i) => (index === i ? { ...item, value: event.target.value } : item))
              )
            }
            required
            placeholder="公网 IP、CIDR 或 home.example.com"
          />
          <Button
            type="button"
            variant="ghost"
            size="icon"
            aria-label={"删除来源 " + (index + 1)}
            onClick={() => setRows(rows.filter((_, i) => i !== index))}
          >
            <Trash2 />
          </Button>
        </div>
      ))}
      <p className="text-xs text-muted-foreground">
        {registry
          ? "必须启用至少一个公网来源。请填写客户端出口地址，直接连接代理，避免经 CDN 或反代访问。"
          : rule.protocol === "forward"
            ? "免账号时必须限制来源。"
            : "不填写来源将允许所有客户端。"}{" "}
        DDNS 解析失败时立即撤销该来源的旧地址，其他来源继续生效。
      </p>
      <label className="flex items-center gap-3">
        DDNS 刷新间隔（秒）
        <Input
          className="w-28"
          type="number"
          min={10}
          max={86400}
          name="refresh"
          defaultValue={rule.refresh || 60}
        />
      </label>
    </fieldset>
  );
}
