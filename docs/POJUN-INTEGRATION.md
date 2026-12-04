# Pojun 功能整合

本次以 [Pojun `31a334561e64c73d69ca78f7417ec17f15c7882f`](https://github.com/chu0119/Pojun/tree/31a334561e64c73d69ca78f7417ec17f15c7882f)
對照 ARTEX-ymh `f7e5bfff451540e5bf8b0d8fb34e6f1d0c815c2d`，選用四項已實作的功能思路，依本專案的資料模型與既有 API 整合。

## 功能與使用位置

| 功能 | 使用方式 | 實際行為 |
| --- | --- | --- |
| LLM 熔斷紀錄 | 原有 LLM 輪詢設定，無需新增設定 | 串流中途出錯也計入供應商失敗；已交付的串流不會重送。後續請求可跳過已熔斷的通道。取消與請求格式錯誤不清除舊失敗紀錄。 |
| MCP 連線檢查 | 系統 → MCP；點開服務 → 工具列表 →「檢查連線並更新工具」 | 顯示上次檢查時間、成功／失敗、耗時與工具數；工具快取與檢查結果分別標示。 |
| 任務報告的目標與資產說明 | 任務詳情 → 報告，或既有 `GET /api/report?task=<id>` | 列出每個目標的既存狀態與可用驗收標準；資產限於任務及直接來源任務，不再混入全站資產。 |
| 漏洞報告的複測歷史 | 漏洞發現 → 匯出 → Markdown 彙總或一漏洞一檔 ZIP | 附上所選漏洞的複測紀錄、執行狀態、已完成結論、時間、操作人員補充說明與證據；中文長檔名維持有效 UTF-8。 |

LLM 熔斷沿用既有的完成順序語意：完整成功的回應會清除先前已記錄的失敗。若多個請求同時執行，這裡依回應完成順序更新健康狀態，沒有加入依請求開始時間排序的新政策。

## MCP 檢查的意義

下圖為本機 Chromium 實際操作的示範資料畫面，沒有連線至圖中的外部 MCP。

![MCP 上次檢查結果與工具快取（示範資料）](screenshots/pojun-mcp-health.png)

檢查執行既有 MCP 的連線初始化與 `tools/list`；不會呼叫清單中的工具。
stdio 服務仍會依已保存的設定啟動程序。每次啟動依序檢查所有啟用服務，包含已有快取的服務；啟動檢查非同步執行，不阻塞平台啟動。

- 手動檢查與新增服務時的自動檢查，連線上限沿用 45 秒；啟動檢查每個服務上限 90 秒。結果儲存另有最多 5 秒的期限，伺服器關閉或呼叫端取消也會中止等待。
- 「上次檢查成功」是一次觀測，不保證服務此刻可用；成功且零工具也會如實顯示零。
- 失敗保留上一份成功工具快取，並顯示失敗狀態。檢查不會自動停用服務或改變 Agent 的可見性授權。
- 實際設定變更會使舊結果與工具快取失效，包括啟用或停用。儲存變更不立即發起探測；要立刻更新請按「檢查連線並更新工具」。內容相同的儲存，包括 JSON 空白與欄位順序改變，不會清空觀測。
- 排隊的舊設定在連線前檢查版本；執行中的結果也必須符合目前版本才能寫回。同設定的較舊檢查不能蓋掉較新的已完成結果。時間戳精度為微秒；相同時間戳保留先寫入的觀測與工具快取。
- 通過連線前版本檢查後，此次探測即使用該份設定。後續編輯會使結果失效，但不能撤回已開始的連線或程序；版本檢查不是與遠端連線共用的原子操作。
- 健康檢查只保存本地錯誤分類，不保存遠端回應本文、URL、命令參數或認證內容。這項保證限於本次健康檢查的結果與相關記錄，不代表整個平台所有既有記錄都已經過新的過濾。

設定版本保護的是檢查結果的寫回，不提供多人編輯的衝突偵測；設定表單仍沿用最後儲存為準的行為。

## 報告中的資料界線

### 目標與覆蓋

目標的「已記錄達成」來自目前儲存的 goal 狀態，不是匯出時重新驗證漏洞。
缺少結構化目標、未知狀態或無效內容都不會被當成已完成；部分達成會明確標示。
已放棄的目標另外列出與計數，不計入達成，也不混入未知狀態。
這次改動不修改任務狀態，也不改變目標證明的生命週期。

資產使用現有任務覆蓋 API 的同一套定義：本任務及直接來源任務的範圍匹配資產與圖中錨定資產。
「有事實紀錄」只代表存在對應的 fact，不代表所有測試完成或資產安全。
沒有範圍規則、沒有匹配資產或關閉覆蓋統計，都會另行說明。
目標與發現以 keyset 分頁讀取，不再悄悄截斷於 1,000 筆；兩者合計最多 100,000 條節點、64 MiB JSON 內容。
節點讀取前先在同一個唯讀資料庫快照檢查總量，超限回 HTTP 413，不輸出截斷或資料缺漏的報告；分頁查詢接受請求取消。
此快照只涵蓋目標與發現節點，資產覆蓋仍由另一個查詢讀取，不是凍結整個任務的資料庫快照。

### 複測歷史

只有執行狀態為 `completed` 的複測才顯示最終「已修復／仍可重現／無法確認」結論。
待執行、執行中、已停止或失敗的紀錄，即使已保存暫時結論，也只呈現過程資料。
漏洞處置狀態與複測結論分開說明。匯出不會發起複測或連線至測試目標。

每次複測歷史以相同的唯讀資料庫快照完成數量檢查與批次讀取；只讀所選漏洞。
最多選取 10,000 個漏洞、包含 2,000 條複測歷史或 16 MiB 複測文字，任一超限回 HTTP 413，請縮小選取範圍；複測歷史讀取期限為 15 秒，不含其他匯出步驟。
讀取失敗在下載開始前回報錯誤，不輸出缺少歷史的成功報告。
不輸出原始 Agent 快照、會話全文、會話 ID 或執行階段的原始錯誤；補充說明、摘要與證據仍可能含使用者保存的敏感資料，沿用原有匯出權限與操作流程。

複測歷史接入的是漏洞 Markdown／ZIP 匯出。CSV、JSON 與任務總覽報告的資料格式不增加複測欄位；這次沒有加入 DOCX。

## 資料遷移與回復

MCP 表新增 `config_revision`、`health`、`health_started_at` 三個欄位，透過既有冪等 schema 遷移補上；舊資料先顯示尚未檢查。
其餘功能沿用現有資料表，不新增服務、環境變數或套件。
回復程式碼後，新增欄位可以保留；原有設定、任務、證據與複測紀錄不需轉換。
設定版本與失效處理依賴新版儲存流程；部署與回復時應先停止原有服務，再以另一版本啟動。同一資料庫的新舊版本同時寫入不在這次保證範圍。

### CI 發現的既有相依套件問題

整合時的相依稽核發現，基準版本已鎖定的 `cross-spawn 7.0.6` 受到
[GHSA-ghv9-86vm-4v8m](https://github.com/advisories/GHSA-ghv9-86vm-4v8m) 與
[GHSA-m6qr-m48x-3xhh](https://github.com/advisories/GHSA-m6qr-m48x-3xhh) 影響。
本次只將鎖定檔中的這個間接相依套件更新至 `7.1.2`，符合現有相依版本範圍，未新增套件或略過稽核。
`7.1.1` 另修補 [GHSA-w3gc-668g-rf8f](https://github.com/advisories/GHSA-w3gc-668g-rf8f)，`7.1.2` 也修正 `7.1.0` 引入的 Windows PATH 批次檔行為退化，故採用這個修補版本。
上游修補涉及 Windows `cmd.exe` 的參數處理；換行參數現在會擲出 `TypeError`，批次檔的引號與命令擴充設定也有變更，詳見
[7.1.0](https://github.com/moxystudio/node-cross-spawn/releases/tag/v7.1.0)、
[7.1.1](https://github.com/moxystudio/node-cross-spawn/releases/tag/v7.1.1) 與
[7.1.2](https://github.com/moxystudio/node-cross-spawn/releases/tag/v7.1.2) 版本說明。本次執行的前端驗證環境為 Linux。

## 來源與取捨

| 參考來源（固定版本） | 本次採用方式 |
| --- | --- |
| [`llmpool/pool.go`](https://github.com/chu0119/Pojun/blob/31a334561e64c73d69ca78f7417ec17f15c7882f/llmpool/pool.go) | 整合串流健康記帳概念，保留 ARTEX 的下層呼叫期限故障切換。 |
| [`server/mcpdiscover.go`](https://github.com/chu0119/Pojun/blob/31a334561e64c73d69ca78f7417ec17f15c7882f/server/mcpdiscover.go) | 依本專案重寫可觀測性、原子儲存、設定版本與取消處理；沒有引入上游自動冷卻或工具描述指紋子系統。 |
| [`report/goals.go`](https://github.com/chu0119/Pojun/blob/31a334561e64c73d69ca78f7417ec17f15c7882f/report/goals.go)、[`report/report.go`](https://github.com/chu0119/Pojun/blob/31a334561e64c73d69ca78f7417ec17f15c7882f/report/report.go) | 使用 ARTEX 的既存 goal 與任務覆蓋定義，未知資料保留，避免錯稱已驗證完成。 |
| [`server/report_export.go`](https://github.com/chu0119/Pojun/blob/31a334561e64c73d69ca78f7417ec17f15c7882f/server/report_export.go)、[`report/docx_build.go`](https://github.com/chu0119/Pojun/blob/31a334561e64c73d69ca78f7417ec17f15c7882f/report/docx_build.go)、[`report/sanitize.go`](https://github.com/chu0119/Pojun/blob/31a334561e64c73d69ca78f7417ec17f15c7882f/report/sanitize.go) | 將複測交付與 UTF-8 檔名處理概念接入現有 Markdown／ZIP，採批次查詢與明確失敗回應。 |

兩個專案的根目錄 `LICENSE` 都標示 AGPL-3.0；Pojun README 另有用途限制文字，不能僅憑 license metadata 宣稱所有內容的再利用條件已經釐清。
本次依現有 ARTEX 介面與資料模型實作上述行為，沒有整包匯入上游程式、技能、圖片或字型。
特別是上游 DOCX 內嵌字型只有「使用者提供」說明，未隨本次移入。

未直接整合的其他功能：供應商額度查詢包含非公開端點假設；空報告自動補寫會改變 LLM 花費與背景任務生命週期；完整評測平台及 DOCX 需要各自的資料與使用流程設計。
已存在的搜尋供應商、System One 審查、目標證明一致性與證據隱私 PR 保持各自範圍，本次不重複匯入。

## 開發驗證

以 Go 1.27.4、PostgreSQL 17 與 Node 24 執行；資料庫必須是獨立測試資料庫。
設定既有的 `ARTEX_PG_DSN` 與 `ARTEX_AUTH_TEST_DSN` 測試連線；後者用於隔離 schema 的測試，包含 MCP 啟動檢查，避免讀取或連線至資料庫中的其他 MCP 設定。

```sh
go test -race -count=1 -p=1 ./llmpool ./report ./db ./server \
  -run '^(TestStreamFault|TestCallerAndRequest|TestSuccessfulRequests|TestInterruptedConsumption|TestMCP|TestTaskReport|TestFindingRetest|TestFindingFilenameRetains)'
go vet ./...
go test -count=1 -p=1 ./...
cd web
npm ci
node --test src/lib/mcp-health.test.mjs
npm run test:e2e:config
npx playwright install chromium
npm run e2e:mcp
npx tsc --noEmit
NEXT_EXPORT=1 npm run build -- --webpack
```

網路相關測試使用本機合成 MCP／LLM 回應；不需要付費模型帳號或真實測試目標。CI 另檢查指定測試確實執行且通過，不能以跳過資料庫測試代替通過。
