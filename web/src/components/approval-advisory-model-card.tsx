"use client";

import * as React from "react";
import { toast } from "sonner";

import { Button } from "@/components/ui/button";
import { Card, CardContent } from "@/components/ui/card";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { getAdvisoryModelConfig, setAdvisoryModelConfig } from "@/lib/approval-advisory-model";
import {
  type AdvisoryModelConfig,
  advisoryModelUpdate,
  DEFAULT_ADVISORY_MODEL,
  SYSTEM_ONE_CONSOLE_ENDPOINT,
  SYSTEM_ONE_GO_ENDPOINT,
  SYSTEM_ONE_MODELS,
} from "@/lib/approval-advisory-model-state";
import { MOCK } from "@/lib/mock/enabled";

export function ApprovalAdvisoryModelCard() {
  const id = React.useId();
  const [config, setConfig] = React.useState<AdvisoryModelConfig>({ ...DEFAULT_ADVISORY_MODEL });
  const [saved, setSaved] = React.useState<AdvisoryModelConfig | null>(null);
  const [apiKey, setAPIKey] = React.useState("");
  const [clearAPIKey, setClearAPIKey] = React.useState(false);
  const [loading, setLoading] = React.useState(true);
  const [saving, setSaving] = React.useState(false);
  const [error, setError] = React.useState("");
  const [reload, setReload] = React.useState(0);

  // biome-ignore lint/correctness/useExhaustiveDependencies: reload retries the configuration GET.
  React.useEffect(() => {
    const controller = new AbortController();
    setLoading(true);
    setError("");
    void getAdvisoryModelConfig(controller.signal)
      .then((next) => {
        if (controller.signal.aborted) return;
        setConfig(next);
        setSaved(next);
      })
      .catch((e: Error) => {
        if (!controller.signal.aborted) setError(e.message);
      })
      .finally(() => {
        if (!controller.signal.aborted) setLoading(false);
      });
    return () => controller.abort();
  }, [reload]);

  async function save() {
    if (!saved || saving || MOCK) return;
    setError("");
    setSaving(true);
    try {
      const next = await setAdvisoryModelConfig(advisoryModelUpdate(config, saved, apiKey, clearAPIKey));
      setConfig(next);
      setSaved(next);
      setAPIKey("");
      setClearAPIKey(false);
      toast.success("審批記錄審查模型已儲存");
    } catch (e) {
      setError((e as Error).message);
    } finally {
      setSaving(false);
    }
  }

  return (
    <Card className="mt-4">
      <CardContent className="space-y-4 p-4">
        <div className="space-y-1">
          <h3 className="text-sm font-semibold">審批記錄審查模型</h3>
          <p className="text-muted-foreground text-xs leading-6">
            手動與背景智慧審查共用此設定，產生供人工判斷的風險建議。儲存後，舊模型的審查結果會標示為歷史建議。
          </p>
        </div>
        <form
          onSubmit={(event) => {
            event.preventDefault();
            void save();
          }}
        >
          <fieldset disabled={loading || saving || !saved || MOCK} className="space-y-4">
            <legend className="sr-only">審批記錄審查模型</legend>
            <div className="space-y-1.5">
              <Label htmlFor={`${id}-provider`}>審查方式</Label>
              <Select
                value={config.provider}
                onValueChange={(value) => {
                  if (value !== "llm" && value !== "system_one") return;
                  setConfig((current) => ({ ...current, provider: value }));
                  setClearAPIKey(false);
                }}
              >
                <SelectTrigger id={`${id}-provider`} className="w-full sm:max-w-sm">
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  <SelectItem value="llm">沿用裁判聊天模型</SelectItem>
                  <SelectItem value="system_one">System One decision model</SelectItem>
                </SelectContent>
              </Select>
            </div>
            {config.provider === "system_one" ? (
              <>
                <p className="text-muted-foreground text-xs leading-6">
                  System One 回傳風險、建議分類及各選項機率，不產生文字推理。審批記錄會保留原始分類；端點若提供信心分數，也會一併顯示。
                </p>
                <div className="space-y-2">
                  <Label htmlFor={`${id}-endpoint`}>API 端點</Label>
                  <div className="flex flex-wrap gap-2">
                    <Button
                      type="button"
                      size="sm"
                      variant="outline"
                      aria-pressed={config.endpoint === SYSTEM_ONE_GO_ENDPOINT}
                      onClick={() => setConfig((current) => ({ ...current, endpoint: SYSTEM_ONE_GO_ENDPOINT }))}
                    >
                      OpenCode Go
                    </Button>
                    <Button
                      type="button"
                      size="sm"
                      variant="outline"
                      aria-pressed={config.endpoint === SYSTEM_ONE_CONSOLE_ENDPOINT}
                      onClick={() => setConfig((current) => ({ ...current, endpoint: SYSTEM_ONE_CONSOLE_ENDPOINT }))}
                    >
                      OpenCode Console
                    </Button>
                  </div>
                  <Input
                    id={`${id}-endpoint`}
                    type="url"
                    required
                    spellCheck={false}
                    value={config.endpoint}
                    onChange={(event) => setConfig((current) => ({ ...current, endpoint: event.target.value }))}
                  />
                  <p className="text-muted-foreground text-xs">
                    可填入相容的 System One 端點。Go 與 Console 請使用各自適用的金鑰。
                  </p>
                </div>
                <div className="space-y-1.5">
                  <Label htmlFor={`${id}-model`}>Decision model</Label>
                  <Input
                    id={`${id}-model`}
                    list={`${id}-models`}
                    required
                    spellCheck={false}
                    value={config.model}
                    onChange={(event) => setConfig((current) => ({ ...current, model: event.target.value }))}
                  />
                  <datalist id={`${id}-models`}>
                    {SYSTEM_ONE_MODELS.map((model) => (
                      <option key={model} value={model} />
                    ))}
                  </datalist>
                  <p className="text-muted-foreground text-xs">可選建議型號，或輸入端點支援的其他模型名稱。</p>
                </div>
                <div className="space-y-1.5">
                  <Label htmlFor={`${id}-key`}>API Key</Label>
                  <Input
                    id={`${id}-key`}
                    type="password"
                    autoComplete="new-password"
                    spellCheck={false}
                    value={apiKey}
                    placeholder={saved?.api_key_set ? "已設定；留空保留原金鑰" : "輸入 API Key"}
                    aria-describedby={`${id}-key-help`}
                    onChange={(event) => {
                      setAPIKey(event.target.value);
                      setClearAPIKey(false);
                    }}
                  />
                  <p id={`${id}-key-help`} className="text-muted-foreground text-xs">
                    {saved?.api_key_set ? "金鑰已設定，讀取設定不會回傳金鑰。" : "尚未設定金鑰。"}
                    變更端點時需重新輸入金鑰。
                  </p>
                </div>
              </>
            ) : (
              <div className="space-y-3">
                <p className="text-muted-foreground text-xs">使用上方「裁判模型」設定的聊天模型與既有文字審查格式。</p>
                {saved?.api_key_set ? (
                  <label className="flex items-center gap-2 text-xs">
                    <input
                      type="checkbox"
                      checked={clearAPIKey}
                      onChange={(event) => {
                        setClearAPIKey(event.target.checked);
                        if (event.target.checked) setAPIKey("");
                      }}
                    />
                    一併刪除已儲存的 System One API Key
                  </label>
                ) : null}
              </div>
            )}
            <Button type="submit" size="sm">
              {saving ? "儲存中…" : "儲存審查模型"}
            </Button>
          </fieldset>
        </form>
        {loading ? (
          <p role="status" className="text-muted-foreground text-xs">
            載入模型設定中…
          </p>
        ) : null}
        {error ? (
          <div role="alert" className="space-y-2">
            <p className="text-destructive text-xs">{error}</p>
            {!saved ? (
              <Button variant="outline" size="sm" disabled={loading} onClick={() => setReload((value) => value + 1)}>
                重新載入
              </Button>
            ) : null}
          </div>
        ) : null}
        {MOCK ? <p className="text-muted-foreground text-xs">演示模式不儲存設定或呼叫模型。</p> : null}
      </CardContent>
    </Card>
  );
}
