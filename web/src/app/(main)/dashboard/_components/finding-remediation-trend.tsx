"use client";

import * as React from "react";

import { Bar, BarChart, CartesianGrid, XAxis, YAxis } from "recharts";

import { Button } from "@/components/ui/button";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { type ChartConfig, ChartContainer, ChartTooltip, ChartTooltipContent } from "@/components/ui/chart";
import { buildFindingTrend } from "@/lib/finding-remediation-trend.mjs";
import type { Finding } from "@/lib/types";

const WINDOWS = [7, 14, 30] as const;
const chartConfig = {
  fixed: { label: "已修复", color: "hsl(160 60% 40%)" },
  otherClosed: { label: "其他已结案", color: "hsl(217 55% 55%)" },
  unresolved: { label: "未结案 / 未知", color: "hsl(30 85% 50%)" },
} satisfies ChartConfig;

export function FindingRemediationTrend({
  findings,
  snapshotAt,
}: {
  findings: Finding[];
  snapshotAt: number | null;
}) {
  const [days, setDays] = React.useState<(typeof WINDOWS)[number]>(7);
  const trend = React.useMemo(
    () => (snapshotAt === null ? null : buildFindingTrend(findings, days, snapshotAt)),
    [findings, days, snapshotAt],
  );

  return (
    <Card>
      <CardHeader>
        <div className="flex flex-wrap items-start justify-between gap-3">
          <div className="min-w-0 space-y-1">
            <CardTitle>漏洞修复状态趋势</CardTitle>
            <CardDescription>
              按发现日期（浏览器本地时区）分组，显示当前记录状态；不是历史修复事件统计。
            </CardDescription>
          </div>
          <div className="flex flex-wrap gap-1" role="group" aria-label="统计时间范围">
            {WINDOWS.map((window) => (
              <Button
                key={window}
                size="sm"
                variant={days === window ? "secondary" : "outline"}
                aria-pressed={days === window}
                onClick={() => setDays(window)}
              >
                {window} 天
              </Button>
            ))}
          </div>
        </div>
      </CardHeader>
      <CardContent className="space-y-3">
        {trend === null ? (
          <p className="text-sm text-muted-foreground">尚未取得发现数据。</p>
        ) : (
          <>
            <div className="grid grid-cols-2 gap-2 sm:grid-cols-4">
              {[
                ["记录总数", trend.total],
                ["已修复", trend.summary.fixed],
                ["其他已结案", trend.summary.otherClosed],
                ["未结案 / 未知", trend.summary.unresolved],
              ].map(([label, value]) => (
                <div key={label} className="rounded-md border p-2">
                  <div className="text-xs text-muted-foreground">{label}</div>
                  <div className="text-lg font-semibold tabular-nums">{value}</div>
                </div>
              ))}
            </div>
            {trend.total === 0 ? (
              <p className="py-6 text-center text-sm text-muted-foreground">所选日期范围暂无记录。</p>
            ) : (
              <ChartContainer config={chartConfig} className="h-[200px] w-full">
                <BarChart accessibilityLayer data={trend.buckets} maxBarSize={36}>
                  <CartesianGrid vertical={false} />
                  <XAxis dataKey="label" tickLine={false} axisLine={false} interval="preserveStartEnd" />
                  <YAxis allowDecimals={false} tickLine={false} axisLine={false} width={36} />
                  <ChartTooltip content={<ChartTooltipContent />} />
                  <Bar dataKey="fixed" stackId="status" fill="var(--color-fixed)" />
                  <Bar dataKey="otherClosed" stackId="status" fill="var(--color-otherClosed)" />
                  <Bar dataKey="unresolved" stackId="status" fill="var(--color-unresolved)" />
                </BarChart>
              </ChartContainer>
            )}
            <div className="flex flex-wrap gap-x-4 gap-y-1 text-xs text-muted-foreground">
              <span>其他已结案包括已处理、误报、忽略、重复及风险接受，不计为修复。</span>
              <span>数据快照：{snapshotAt === null ? "—" : new Date(snapshotAt).toLocaleString()}</span>
            </div>
          </>
        )}
      </CardContent>
    </Card>
  );
}
