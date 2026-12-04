# 網路搜尋服務商設定

ARTEX 的 `web_search` 統一回傳標題、網址、摘要與排名。全域搜尋預設關閉；啟用後仍受各代理自己的搜尋開關控制。完整網頁讀取沿用 `WebFetch`。

## 可選服務

| 設定值 | 介面名稱 | 憑證 | API 規格 |
| --- | --- | --- | --- |
| `ddgs` | DuckDuckGo | 不需要 Key | 沿用 norma 的 DuckDuckGo HTML 搜尋 |
| `brave-free` | Brave Search | Brave API Key | 沿用既有整合 |
| `tavily` | Tavily | Tavily API Key | 沿用既有整合 |
| `deepseek` | DeepSeek | 使用目前啟用的 LLM 設定 | 需支援搜尋工具的 Anthropic 相容介面；每次搜尋包含模型呼叫 |
| `anspire` | Anspire AI Search | Anspire API Key | [官方文件](https://open.anspire.cn/document/docs/searchApi/) |
| `bocha` | Bocha Web Search | Bocha API Key | [Web Search](https://docs.bocha.cn/api/web-search) |
| `bocha-ai` | Bocha AI Search | 與 Web Search 共用 Bocha Key | [AI Search](https://docs.bocha.cn/api/ai-search) |
| `exa` | Exa | Exa API Key | [Search](https://exa.ai/docs/reference/search) |
| `firecrawl` | Firecrawl | 本整合使用 Firecrawl API Key | [v2 Search](https://docs.firecrawl.dev/api-reference/endpoint/search) |

Bocha Web Search 與 AI Search 是不同端點。AI Search 使用非串流模式，要求 `answer:false`，只整理網頁來源，不把模型生成的答案當成來源。Exa 明確要求 highlights 摘要。Firecrawl 使用 `/v2/search` 的 `data.web`，不開啟逐頁全文抓取。

## 從介面設定

1. 開啟「系統設定」的「網路搜尋」區塊。
2. 開啟全域搜尋，從服務商選單選擇要使用的服務。
3. 在目前服務商的 API Key 欄位貼上金鑰並儲存。頁面只回報「已設定」，不會讀回原始 Key。每家 Key 分開保存，切換服務商不會清除其他 Key；Bocha 的兩種模式共用一組。
4. 若搜尋 API 必須經過代理，在搜尋專用代理欄位填入 `http://`、`https://` 或 `socks5://` 網址並儲存。留空代表直接連線。這個設定與任務流量代理分開。
5. 按「測試搜尋」。測試使用目前選擇的服務商、畫面上的代理與尚未儲存的 Key；Key 欄位空白時使用已儲存的 Key。測試不會替你儲存。此按鈕會對所選服務發出一次真實搜尋，依該帳號方案計算用量。
6. 到需要搜尋的代理設定，開啟該代理的網路搜尋並儲存。聊天、Planner、Worker 與主代理均沿用相同搜尋介面。新設定透過既有代理重建流程套用；已在執行的單次呼叫仍使用開始時的設定。

清除金鑰請使用「清除」按鈕。空白欄位不會在一般切換或測試時意外刪除已存金鑰。需要 Key 的服務商未設定 Key 時，代理不會得到 `web_search` 工具；其他功能可繼續使用。

## 設定 API

仍使用 `GET /api/settings`、`PUT /api/settings` 與 `POST /api/settings/web-search/test`，沿用既有管理權限驗證。

| 寫入欄位（不在回應中出現） | 回應中的存在旗標 |
| --- | --- |
| `brave_search_api_key` | `brave_key_set` |
| `tavily_search_api_key` | `tavily_key_set` |
| `anspire_search_api_key` | `anspire_key_set` |
| `bocha_search_api_key` | `bocha_key_set` |
| `exa_search_api_key` | `exa_key_set` |
| `firecrawl_search_api_key` | `firecrawl_key_set` |

例如透過既有授權用戶端送出以下 JSON，即可設定 Exa：

```json
{
  "web_search_enabled": true,
  "web_search_backend": "exa",
  "exa_search_api_key": "REPLACE_WITH_YOUR_KEY"
}
```

`PUT` 省略或傳 `null` 的欄位不變；API Key 傳 `""` 代表清除。搜尋設定以同一筆資料庫交易儲存，失敗時不發布部分設定。既有 settings 表即可保存，不需資料庫結構遷移。

測試使用相同欄位，但空白 Key 會沿用已儲存的 Key。省略 `web_search_proxy` 時使用已儲存代理；明確傳 `""` 則測試直接連線。成功回應含 `ok:true`、`backend` 與 `count`，不回傳搜尋內容或 Key。零結果會回報 `ok:false` 與 `count:0`；這表示回應成功解析但沒有可驗證的搜尋結果，不能直接推論是限流。

## 行為與限制

- 預設回傳 5 筆，最多 20 筆。Anspire 向上取 10／20 的文件化數量，再在本機限制回傳筆數；使用混合區域搜尋 `region_mode=2`。
- Anspire 查詢最多 64 個 Unicode 字元；Firecrawl 最多 500 個；Bocha／Exa 使用 ARTEX 的 4,096 字元輸入上限。超過會回報錯誤，不會悄悄截斷問題。
- 新服務商的總請求上限為 30 秒，並遵守呼叫端更早的取消或期限。Firecrawl 伺服器端搜尋期限設為 25 秒。DeepSeek 沿用既有較長的模型搜尋期限。
- 新服務商回應限制 2 MiB；每筆標題最多 500 字、摘要最多 2,000 字。只回傳有效 HTTP(S) 結果網址；不會自動打開搜尋結果。
- 不自動重試或切換到其他服務商。API 驗證失敗、餘額不足、限流、非預期格式、回應過大與逾時會回報錯誤；保留呼叫端取消行為。
- 新服務商不跟隨 HTTP 重新導向，避免 Key 被轉送到另一個目的地；TLS 驗證保持啟用。錯誤不附上原始回應、查詢網址或代理密碼。
- 空白搜尋代理代表直連，不繼承程序的環境代理。Firecrawl 本次整合採 API Key 模式，沒有實作官方部分文件提到的 keyless 模式。未提供自訂端點或自建 Firecrawl 設定。

## 常見問題

| 現象 | 檢查方式 |
| --- | --- |
| 選了服務商，代理仍沒有搜尋工具 | 檢查全域開關、該代理開關、目前服務商的已設定 Key 旗標，並開始新的代理呼叫 |
| HTTP 401／403 | 檢查 Key、服務權限與帳號額度；依該服務文件判讀 |
| HTTP 429 | 等待服務商配額恢復，或調整呼叫頻率；ARTEX 不會自動重試放大用量 |
| 請求失敗／逾時 | 檢查搜尋專用代理、DNS、TLS 與服務狀態；測試直接連線時把代理明確清空 |
| Bocha 的舊端點可用，新端點未確認 | 本版依目前官方文件使用 `api.bocha.cn`；沒有假定舊 `api.bochaai.com` 完全相容 |
| 測試成功但正在執行的代理還用舊設定 | 測試不會儲存設定；先儲存，再確認新的代理執行取得新設定 |

## 驗證範圍

HTTP 契約測試使用本機合成回應；涵蓋請求格式、摘要、空結果、錯誤、取消與資源限制。設定測試涵蓋獨立保存、明確清除、重新載入與交易失敗。這些不代表已使用有效 Key 完成各服務商的線上實測；線上帳號與額度仍需由部署者的「測試搜尋」確認。

版本固定、授權與設計比較見 [研究紀錄](research/web-search-providers.md)。
