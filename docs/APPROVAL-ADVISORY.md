# 攔截審批：智慧審查與 System One

## 使用

在 **系統 → 攔截 → 模型配置** 可選啟用 **背景智慧審查**（需勾選資料外送同意）。啟用後，新進入 `pending` 的審批會由背景 worker 自動排程審查，無需手動點擊；UI 會自動輪詢顯示佇列／進行中／完成狀態。仍可在詳情內 **手動審查** 或 **停止自動重試**。手動與背景皆不變更核准結果。演示模式不呼叫模型。

在同頁的 **審批記錄審查模型** 選擇審查方式。預設「沿用裁判聊天模型」維持原有行為：使用上方裁判模型的 profile；未指定（ID 0）時使用當下的全域啟用 profile。明確指定的 profile 不存在或不可用時失敗，不另找其他模型。也可以選擇 **System One decision model**，使用獨立的分類端點、模型與 API Key；這個模式不需要聊天 profile。手動與背景審查共用這個選擇。

此功能不建立 Agent，也不使用執行 harness、工具清單或模型故障轉移鏈。自動兜底裁判的啟用開關不等於審查開關：停用兜底裁判仍可要求這次諮詢。此設定只控制審批記錄的智慧審查，不改變原有兜底裁判的 allow／ask／deny 流程。

回應包括風險（低／中／高／極高／無法判定）、理由、成功後影響與人工檢查建議。**低風險或「可考慮核准」都不是授權**。人工核准／拒絕按鈕仍獨立運作，模型結果不會改變 `intercept_pending.status`、`decision_source`、`decided_at` 或喚醒執行者。

### 設定 OpenCode Go 的 System One

1. 開啟 **系統 → 攔截 → 模型配置**。
2. 在 **審批記錄審查模型** 將審查方式改成 **System One decision model**。
3. 點選 **OpenCode Go**。完整端點應為 `https://opencode.ai/inference/go/systemone/v1/systemone`；保留 `/go/` 才是 Go 通道。
4. 模型填入 `jev-1.14`，或選擇端點支援的 `gemini-decision-1`、`gpt-6-luna-decision`。欄位也接受其他相容模型名稱，實際可用性依服務帳號與端點而定。
5. 在 **API Key** 填入對應的 OpenCode 金鑰，按 **儲存審查模型**。金鑰儲存在伺服器；讀回設定只回傳「是否已設定」。之後留空可保留金鑰。切換端點時必須重新輸入該端點的金鑰。
6. 要自動審查新紀錄，啟用同頁的 **背景智慧審查**，確認資料外送，設定並行數、重試與每日次數預算，再儲存。只儲存模型不會啟用背景審查或呼叫模型。
7. 開啟一筆待處理的 **審批記錄**，等待背景結果，或按 **手動審查**。畫面會顯示風險與建議分類、每個選項的機率、信心分數、設定模型及端點實際回傳的模型版本。

也可點選 **OpenCode Console** 使用 `https://opencode.ai/inference/systemone/v1/systemone`，或填入相容 System One 端點，例如 TypeSafe 的 `https://api.typesafe.ai/v1/systemone`。不同服務需使用各自適用的金鑰。可填完整端點，或以 `/v1` 結尾的 base URL，後端會補上 `/systemone`。遠端端點必須為 HTTPS；HTTP 僅接受明確的本機回環位址。拒絕含 URL 帳密、query、fragment 的端點，也不跟隨重新導向。

**System One 回傳分類，不產生文字推理。** 這個實作一次詢問風險與人工處理建議，保存兩個分類的原始機率分布及信心分數。理由／成功後影響區塊會明確說明模型未提供文字分析；顯示的繁中標籤說明是固定模板。信心分數描述分布形狀，與所選答案的機率不同，兩者都不是「操作安全機率」，也不作為放行門檻。`unknown` 風險必須搭配 `needs_investigation`，不一致的回應視為失敗。

切回「沿用裁判聊天模型」即可恢復原本的文字審查；可一併勾選刪除已儲存的 System One 金鑰。更換 provider、端點、模型或金鑰都會更新設定版本，使舊結果失效。推理進行中更換設定，舊回應也不能成為目前建議。

協定與服務依據：[OpenCode Go](https://opencode.ai/docs/console/go/)、[OpenCode Console 模型](https://opencode.ai/docs/console/models/)、[TypeSafe System One API](https://docs.typesafe.ai/api/system-one)、[Choice 回應格式](https://docs.typesafe.ai/primitives/choice)、[信心分數定義](https://docs.typesafe.ai/confidence)。

### 原有逾時與放行政策不變

審查不延長原審批期限，不暫停既有等待計時，也不修改一鍵放行或逾時放行設定。已設定的自動／逾時放行仍由既有流程處理；不能把本功能當成防止這些既有政策生效的安全邊界。兩種審查方式都沿用裁判逾時設定，最多 60 秒。聊天模型最多 1536 個輸出 token，沿用 profile 的串流／非串流模式；實際傳輸層重試受同一 deadline 限制。System One 使用單次、非串流 JSON 請求，回應上限 16 KiB，不另加內層重試；背景失敗重試沿用原 worker 的次數與退避。

## 資料與隱私邊界

模型收到本次儲存的工具名稱、原始參數、攔截理由、命中規則 ID、目前攔截規則與設定。任務內的請求另含該任務的範圍宣告和操作限制。範圍宣告不是外部授權的證明。

只有與本次動作相符的 v4 模型輸入快照中「明確選取的使用者背景」和工作目錄會轉送。舊版上下文、完整對話、Worker 排程提示、歷史執行輸出與之前的審查建議不會重新送入模型。沒有 v4 快照會標示背景不可用，不能推定腳本內容、目標環境或授權已查證。審查不讀取參數指定的檔案，也不測試任何命令。

不把 profile API key、System One 金鑰、端點 URL 或代理憑證加入審查輸入；設定快照只包含 provider、模型名稱與不含秘密的版本識別。**原始命令、工具參數、選取背景及操作政策本身可能含敏感資料**。請依所選模型服務的資料處理政策決定是否啟用審查。輸入上限 64 KiB，單個政策項目 16 KiB，各集合最多 200 筆／32 KiB；超出直接拒絕，不截掉可能影響判斷的限制。

結果仍是不可信模型文字，介面以 React 文字節點呈現，不當作 HTML、Markdown、指令或設定執行。解析器拒絕重複／未知欄位、錯誤大小寫、額外 JSON、截斷、過長輸出、非法 UTF-8、工具呼叫與不完整串流。

## 保存、競態與限制

最新一次審查保存在既有 `intercept_pending.audit.approval_advisory`，沿用既有資料保存／刪除邊界，不新增資料表或額外 DDL。原審批 audit 欄位以 JSONB 合併保留，舊紀錄沒有執行快照的事實也保留。**這不是每次重試的完整歷史列表**；重新審查取代上一筆建議。一般審批列表不攜帶審查全文。

PostgreSQL row lock 僅用於短暫認領和保存，不涵蓋模型呼叫。每個審批最多一個未過期的審查租約；重複點擊回傳現有 running 狀態，成功且輸入指紋相同則重用結果。指紋包含動作、選取背景、規則／政策、模型設定版本與審查格式版本。

審查完成時重新比對快照。人工或原逾時流程已處置的審批、動作或政策改變，都不會被稍後到達的模型回應覆寫。舊租約不能覆寫新嘗試。失敗、逾時、取消或失效結果不保留可供放行的結論；由使用者明確重試。程序重啟後，已完成結果仍可讀取，進行中租約到期後才允許重新認領（模型 deadline 外加 30 秒清理寬限）。單一 HTTP handler 最多四個並行審查，不排無界佇列；跨程序只有同一審批的去重是全域的。

成功後政策再改變，或審批已結束，GET 會把結果標為歷史／非 current；此判斷只是 UI 快照，不是可轉用的授權票據。模型結果不保證正確，不能取代人工查證。

## API

`GET /api/intercept/pending/{id}/advisory`：已登入使用者讀取最新審查，無模型呼叫，`Cache-Control: no-store`。

`POST /api/intercept/pending/{id}/advisory`：空 body 或 `{}`，只能審查資料庫中的 pending 動作，不接受替換命令、prompt 或 model。沿用既有 Bearer 認證，無匿名或 SSE ticket 例外。

`POST /api/intercept/pending/{id}/advisory/cancel`：**停止自動重試**（`auto_cancelled`）。不會中斷已在進行中的模型 HTTP 呼叫；若取消發生在推理期間，完成的回應會在保存前丟棄，不會成為「目前建議」。手動審查與人工核准／拒絕不受影響。

**每日預算**僅計入成功**認領**後、**觸發=auto** 的審查次數（非金額上限）；`manual` 路徑不扣減。

`GET/PUT /api/intercept/advisory-auto`：背景審查開關、資料外送同意時間戳、全域並行上限、失敗重試與每日預算。啟用時必須提供 `consent_at`（RFC3339）。

`GET/PUT /api/intercept/advisory-model`：審批記錄審查方式。需登入，回應 `Cache-Control: no-store`。GET 回傳 `provider`（`llm`／`system_one`）、`endpoint`、`model`、`api_key_set`，不回傳金鑰。PUT 範例：

```json
{
  "provider": "system_one",
  "endpoint": "https://opencode.ai/inference/go/systemone/v1/systemone",
  "model": "jev-1.14",
  "api_key": "YOUR_OPENCODE_API_KEY"
}
```

PUT 省略或留空 `api_key` 會保留原值；`clear_api_key: true` 明確清除。啟用 System One 時不能缺少金鑰。變更端點不會把舊金鑰自動帶到新目的地。設定以單一資料列原子保存，不需要 schema migration。

回應 `advisory_only: true`、`approval_status`、`current`、`assessment`。`assessment.state` 為 `running`、`succeeded`、`failed` 或 `stale`，內部 lease ID 不對外輸出。

System One 成功時 `assessment.provider` 為 `system_one`，`assessment.decision` 包含實際 `model` 及 `risk`／`recommendation` 的 `choice`、`probabilities`、`confidence`。`assessment.model` 保留請求模型名稱，因此可同時看見 `jev-1.14` 與解析後的 `jev-1.14.0`。失敗或失效的完成回應不保存分類結果。System One 未接入聊天 profile 的 token／費用統計；每日預算仍是背景審查的請求次數，不是假設的金額上限。

HTTP 200：已保存／重用結果（仍須檢查 state，200 不代表模型成功）；202：加入既有審查；400：錯誤請求；401：未認證；404：無紀錄；409：審批已結束或動作已改變；413：請求 body 太大；429：本服務審查容量已滿；503：無法取得模型／完整政策快照或保存結果。錯誤回應不包含原始模型／provider 錯誤。

## 驗證

新增測試使用固定假模型和隔離／明確 opt-in 的測試 PostgreSQL，不連真實 LLM，不執行被審查工具，不掃描外部目標。CI 對選取測試逐一要求 PASS，任何 SKIP、缺測或失敗皆不通過。

- `approvalreview`：嚴格 schema、重複欄位、UTF-8、大小與指紋。
- `approvalreview/system_one_test.go`：本機 HTTP request/response 契約、金鑰邊界、取消、deadline、重新導向、429 等錯誤、機率完整性、分類與最大機率一致性、信心分數與機率分離。
- `db`：多連線單一租約、持久快取、人工決策、過期租約、舊回應、動作變更、原 audit 與舊紀錄缺失快照保留。
- `server`：實際 HTTP 路由／JWT、GET 不呼叫、手動重試與快取、重複點擊、人工決策競態、模型格式／工具／逾時失敗、敏感錯誤不外洩、scope／背景界線、取消與容量。
- `server/approval_advisory_model_test.go`：System One 設定認證與金鑰保留／移除、端點切換、防止無效設定部分寫入、無聊天 profile 的審查、分類持久保存、切換模型／金鑰時的競態、背景預算與快取、失敗時不切換其他模型。
- `web/tests/approval-advisory.test.mjs`：結果與紀錄 ID／狀態一致性、已完成／失效建議、租約有界輪詢。另執行 TypeScript 型別檢查與正式靜態建置。
- `web/tests/approval-advisory-model.test.mjs`：設定 payload、保留與清除金鑰、端點變更需新金鑰、缺少設定的表單錯誤。
- `cd web && npm run test:e2e:config`：驗證兩套 Playwright 測試探索互斥，不啟動瀏覽器、後端或模型。`npm run test:e2e` 保留 reproduction harness；`npm run e2e:advisory` 使用獨立 `playwright.advisory.config.ts`，需先啟動 advisory harness。
- 本機瀏覽器 E2E（`scripts/e2e-advisory.sh`，Playwright + 拋棄式 PG + `advisoryFake`）：驗證審批列表、背景自動狀態文案與取消標籤；不跑真實 LLM。

這些自動測試不等於真實 provider 行為、多 replica 壓力或正式部署已驗收；發布時應另外檢查實際 UI、反向代理逾時及既有審批計時設定。

### 本機 E2E 與簽名金鑰 hygiene

- Playwright harness 僅使用記憶體內測試用 JWT 材料（與 `auth_test.go` 同源常數）及 `t.TempDir()` 資料目錄；**不得**在 repo 內留下 `server/jwt.key`。
- `scripts/check-advisory-commit-hygiene.sh` 與 `TestAdvisoryCommitHygieneForbiddenPaths` 阻擋重新追蹤 `jwt.key`／`web/out`。
- **歷史暴露：** 若曾誤將執行時產生的 `jwt.key` 推上遠端，僅從最新 tree 刪除**不能**視為輪替完成；擁有者須依部署紀錄判斷是否需撤銷／重簽，本文件不記錄金鑰內容或指紋。
