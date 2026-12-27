# HexBrain 用戶端

`hexbrain` 是 https://hexbrainai.com 的唯讀 HTTP 用戶端。HexBrain 收錄
HackerOne 公開披露的漏洞報告（2026-12 快照：15,316 份報告、430 個 program、
18 個漏洞類別、217 個 weakness），以及 playbook、bypass / payload 庫、CVE
查詢與 program 攻擊面。

## API

- REST：`POST https://hexbrainai.com/api/v1/<tool>`，JSON body 為參數
- MCP：`https://hexbrainai.com/api/mcp`（streamable HTTP）
- 認證：`Authorization: Bearer <key>`；key 在 https://hexbrainai.com/account
  以 Google 登入建立（只顯示一次）
- 限額：每帳號 90 次/分、200 次/日（UTC 午夜重置）；回應帶
  `RateLimit-Remaining`、`RateLimit-Reset`、`X-RateLimit-Remaining-Day`，
  429 帶 `Retry-After`
- 錯誤：`{"error": "…"}`，狀態 400/401/404/429
- 公開免 key：`/feed`（新披露報告的 Atom feed）

## 工具（11 個）

| tool | 用途 |
|---|---|
| `list_classes` | 列出漏洞類別（含報告數、總獎金） |
| `search_reports` | 依 free text、類別、program、severity、bounty、狀態搜報告 |
| `get_report` | 取單篇報告全文（HackerOne id） |
| `get_testing_playbook` | 某類漏洞的攻擊手法 playbook（可限定 program） |
| `get_program_history` | 某 program 的歷史：類別分布、獎金、熱門報告 |
| `find_bypasses` | 找繞過某種防護（WAF/CSP/SSRF/2FA…）的實例 |
| `find_payloads` | payload 庫 |
| `plan_tests` | 對某功能產出測試計畫 |
| `find_cves` | CVE 查詢 |
| `get_attack_surface` | program 的攻擊面（子網域等） |
| `get_cve` | 單一 CVE 詳情 |

## 目前狀態（本 PR）

只有用戶端 + 單元測試（httptest，無外部網路）：

- `Call(ctx, tool, args, *RateLimit)` 發一次呼叫，回原始 JSON
- 非 2xx 轉 `*APIError`（含伺服器原句訊息與 429 的 `RetryAfter`）
- 未知 tool 不會連網；空白 key 不送 `Authorization` 標頭
- 回應大小上限 8 MiB，預設 30 秒逾時

**尚未接線**：沒有新增 agent 工具、沒有設定頁欄位、沒有把 key 存進 DB。
接線時預期做法（待定）：在 `System → Settings` 存 key（走 secretbox 加密），
agent 端加 `hexbrain_*` 工具或 web_search 同級的查詢選項。

## 未驗證

- 因為需要 operator 的 API key（Google 登入建立），**從未對正式端點送出
  認證呼叫**；回應結構只依 https://hexbrainai.com/docs 的說明撰寫
