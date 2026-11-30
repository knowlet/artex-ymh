package agent

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/Autumn-27/norma/llm"
	"github.com/Autumn-27/norma/permission"
	actool "github.com/Autumn-27/norma/tool"
)

func configuredSearch(backend string) WebSearchOpts {
	return WebSearchOpts{
		Enabled: true, Backend: backend, BraveKey: "fixture-brave", TavilyKey: "fixture-tavily",
		AnspireKey: "fixture-anspire", BochaKey: "fixture-bocha", ExaKey: "fixture-exa", FirecrawlKey: "fixture-firecrawl",
		DeepSeekBaseURL: "https://api.deepseek.com/anthropic", DeepSeekAPIKey: "fixture-deepseek", DeepSeekModel: "deepseek-chat",
	}
}

func TestWebSearchAssemblyAndProviderKeyIsolation(t *testing.T) {
	base := []actool.CoreTool{actool.Build(actool.Spec{Name: "fixture-tool"})}
	for _, backend := range []string{"ddgs", "brave-free", "tavily", "deepseek", "anspire", "bocha", "bocha-ai", "exa", "firecrawl"} {
		t.Run(backend, func(t *testing.T) {
			o := configuredSearch(backend)
			got := withWebSearch(base, o)
			if len(got) != 2 || got[0] != base[0] || got[1].Name() != "web_search" {
				t.Fatal("configured tool missing from assembly")
			}
			o.Enabled = false
			if got := withWebSearch(base, o); len(got) != 1 {
				t.Fatal("global disable still exposes search")
			}
			if backend == "ddgs" || backend == "deepseek" {
				return
			}
			// Another provider's key must never enable the selected backend.
			o = WebSearchOpts{Enabled: true, Backend: backend}
			if backend == "exa" {
				o.AnspireKey = "unrelated-key"
			} else {
				o.ExaKey = "unrelated-key"
			}
			if o.Configured() || len(withWebSearch(base, o)) != 1 {
				t.Fatal("unrelated credentials enabled search")
			}
		})
	}
	if got := withWebSearch(base, configuredSearch("unknown")); len(got) != 1 {
		t.Fatal("unknown backend did not fail closed")
	}
	if configuredSearch(" BOCHA-AI ").apiKey() != "fixture-bocha" {
		t.Fatal("Bocha modes must use the shared Bocha key")
	}
}

func TestWebSearchNewProvidersPreservePermissionAndInputErrors(t *testing.T) {
	for _, backend := range []string{"anspire", "bocha", "bocha-ai", "exa", "firecrawl"} {
		t.Run(backend, func(t *testing.T) {
			tool, err := newWebSearch(configuredSearch(backend))
			if err != nil {
				t.Fatal(err)
			}
			input := json.RawMessage(`{"query":"fixture"}`)
			want := permission.AskUser("web search: fixture")
			if got := tool.CheckPermissions(context.Background(), input, permission.Context{}); !reflect.DeepEqual(got, want) {
				t.Fatalf("permission policy changed: %+v", got)
			}
			if !tool.IsReadOnly(input) || !tool.IsConcurrencySafe(input) {
				t.Fatal("search metadata flags changed")
			}
			for _, invalid := range []string{`{"query":" "}`, `{"query":7}`, `broken`} {
				result, err := tool.Call(context.Background(), json.RawMessage(invalid), nil)
				if err == nil && !result.IsError {
					t.Fatal("invalid input reached search as success")
				}
			}
			ctx, cancel := context.WithCancel(context.Background())
			cancel()
			result, err := tool.Call(ctx, input, nil)
			if err == nil && !result.IsError {
				t.Fatal("cancelled search reported success")
			}
			if strings.Contains(result.Flatten(), "fixture-") {
				t.Fatal("search error exposed API key")
			}
		})
	}
}

func TestWebSearchActualChatRespectsGlobalAndAgentSwitches(t *testing.T) {
	for _, tc := range []struct {
		name                         string
		global, perAgent, configured bool
		want                         int
	}{
		{"enabled", true, true, true, 1},
		{"global off", false, true, true, 0},
		{"agent off", true, false, true, 0},
		{"missing selected key", true, true, false, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			provider := &plannerProgressProvider{step: func(_ context.Context, req llm.CompletionRequest, _ int) ([]llm.StreamEvent, error) {
				calls++
				count := 0
				for _, tool := range req.Tools {
					if tool.Name == "web_search" {
						count++
					}
				}
				if count != tc.want {
					t.Fatalf("model received %d search tools, want %d", count, tc.want)
				}
				return plannerText(), nil
			}}
			chat := NewChatAgent(provider, "fixture-model", t.TempDir(), nil, 8192)
			o := configuredSearch("exa")
			o.Enabled = tc.global
			if !tc.configured {
				o.ExaKey = ""
			}
			chat.SetWebSearch(o)
			_, err := chat.Chat(context.Background(), "fixture-search-agent", "search-fixture", "Describe the tool list without invoking tools.", 1, time.Second*5, tc.perAgent, nil)
			if err != nil || calls == 0 {
				t.Fatalf("actual chat entry point failed: calls=%d err=%v", calls, err)
			}
		})
	}
}
