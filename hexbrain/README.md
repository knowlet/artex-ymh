# HexBrain 用戶端

`hexbrain` 是 https://hexbrainai.com 的唯讀 HTTP 用戶端。HexBrain 收錄
HackerOne 公開披露的漏洞報告（2026-12 快照：15,316 份報告、430 個 program、
18 個漏洞類別、217 個 weakness），以及 playbook、bypass / payload 庫、CVE
查詢與 program 攻擊面。授權全部唯讀。

## API

- REST：`POST https://hexbrainai.com/api/v1/<tool>`，JSON body 為參數
- MCP：`https://hexbrainai.com/api/mcp`（streamable HTTP）
- 認證：`Authorization: Bearer <key>`；key 在 https://hexbrainai.com/account
  以 Google 登入建立（只顯示一次）
- 限額：每帳號 90 次/分、200 次/日（UTC 午夜重置）；回應帶
  `RateLimit-Remaining`、`RateLimit-Reset`、`X-RateLimit-Remaining-Day`，
  429 帶 `Retry-After`
- 錯誤：`{"error": "…"}`，狀態 400/401/404/429
- 請求 body 上限 64 KB

## 工具（11 個）

攻擊流程照官方建議的順序：program 歷史 → 攻擊面 → 每個功能 plan_tests →
每個 bug class 的 playbook → 需要時再查 payloads / bypasses / CVE。

| tool（Go 方法） | 用途 |
|---|---|
| `list_classes`（`ListClasses`） | 列出漏洞類別（報告數、總獎金、H1 weakness）；先呼叫它才知道其他工具能用的 topic 名稱 |
| `search_reports`（`SearchReports`） | 依 free text、class/weakness、program、severity、status、bounty 搜報告（只回標題與 metadata） |
| `get_report`（`GetReport`） | 取單篇報告全文（HackerOne id） |
| `get_testing_playbook`（`GetTestingPlaybook`） | **攻擊模組**：某 class 過去怎麼被打，含節錄與常串連的 class |
| `get_program_history`（`GetProgramHistory`） | 某 program 的歷史：class 分布、獎金、最高票報告 |
| `find_bypasses`（`FindBypasses`） | 繞過某防護（waf/csp/filter/ssrf/2fa/rate…18 種）的實例，附 payload |
| `find_payloads`（`FindPayloads`） | **payload 庫**：60+ topic 的現成 payload 與技巧；空呼叫列出 topics |
| `plan_tests`（`PlanTests`） | 描述一個功能 → 回該測哪些漏洞類別（依實際報告頻率排序） |
| `find_cves`（`FindCVEs`） | 依技術清單找 CVE（是否在野、可利用性、版本是否受影響、確認用請求） |
| `get_attack_surface`（`GetAttackSurface`） | program 的子網域（ProjectDiscovery Chaos）；不等於 scope |
| `get_cve`（`GetCVE`） | **exp 詳情**：公開 exploit 程式碼（Metasploit/Exploit-DB/PoC repo）、引用報告、偵測檢查 |

## 免 key 的公開端點（已用正式站實測）

- `GET /report/<id>.json` → `Report` 結構（`Client.Report`）
- `GET /report/<id>.md` → 純文字（`Client.ReportText`）
- `GET /feed`（可加 `?program=`、`?class=`）→ Atom feed（`Client.Feed`）
- `GET /sitemap.xml`、`GET /llms.txt`

`Report` 的欄位是照 2026-12-27 實際回應（341876）抄的：`id title url source
program weakness weakness_is_guess vuln_class severity bounty_usd votes status
reporter asset asset_type cve_ids submitted_at disclosed_at
removed_from_hackerone summary writeup note`。

## 用法

```go
c := hexbrain.New(key)               // key 可為空，公開端點仍可用
var rate hexbrain.RateLimit
rep, err := c.Report(ctx, 341876)    // 免 key
pb, err := c.GetTestingPlaybook(ctx, hexbrain.PlaybookArgs{Topic: "SSRF", Program: "GitLab"}, &rate)
pl, err := c.FindPayloads(ctx, hexbrain.PayloadArgs{Topic: "XSS", Need: "bypass CSP nonce"}, &rate)
```

`Call`/`CallArgs` 與上面每個方法都回原始 `json.RawMessage`（除了 `Report`
是已解碼結構），因為**尚未拿到 key 打過認證端點**，回應形狀未知；接線前
要先用真 key 跑一次確認。空字串必填欄位（`get_report.id`、
`get_testing_playbook.topic` 等）會在本地就被 `*ArgumentError` 拒絕，
不浪費每日額度。

## 目前狀態

- 已完成：用戶端、11 個 tool 的具名方法與參數結構、公開端點解碼、單元測試
- 已驗：`go vet`／`go test` 全綠；`HEXBRAIN_LIVE=1 go test -run TestLive`
  對正式站 `Report(341876)`（11,296 字 write-up）與 `/feed` 成功
- 未驗：**認證端點**（11 個 tool 的回應形狀）——需 operator 的 API key
- 未接線：沒有新增 agent 工具、沒有設定頁欄位、沒有把 key 存進 DB
