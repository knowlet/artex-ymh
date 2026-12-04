package websearch

import (
	"encoding/json"
	"errors"
	"strings"
)

var (
	errInvalidResponse = errors.New("invalid provider response")
	errProviderFailure = errors.New("provider rejected the search request")
)

type bochaPage struct {
	Name    string `json:"name"`
	URL     string `json:"url"`
	Summary string `json:"summary"`
	Snippet string `json:"snippet"`
}

func (p bochaPage) result() Result {
	return Result{Title: p.Name, URL: p.URL, Description: firstText(p.Summary, p.Snippet)}
}

func decodeResults(backend string, data []byte) ([]Result, error) {
	results := make([]Result, 0)
	switch backend {
	case "anspire":
		var response struct {
			Results *[]struct {
				Title   string `json:"title"`
				URL     string `json:"url"`
				Content string `json:"content"`
			} `json:"results"`
		}
		if json.Unmarshal(data, &response) != nil || response.Results == nil {
			return nil, errInvalidResponse
		}
		for _, r := range *response.Results {
			results = append(results, Result{Title: r.Title, URL: r.URL, Description: r.Content})
		}
	case "bocha":
		var response struct {
			Code json.RawMessage `json:"code"`
			Data *struct {
				WebPages *struct {
					Value []bochaPage `json:"value"`
				} `json:"webPages"`
			} `json:"data"`
		}
		if json.Unmarshal(data, &response) != nil {
			return nil, errInvalidResponse
		}
		if !bochaSuccess(response.Code) {
			return nil, errProviderFailure
		}
		if response.Data == nil {
			return nil, errInvalidResponse
		}
		if response.Data.WebPages != nil {
			for _, p := range response.Data.WebPages.Value {
				results = append(results, p.result())
			}
		}
	case "bocha-ai":
		var response struct {
			Code     json.RawMessage `json:"code"`
			Messages *[]struct {
				Type        string `json:"type"`
				ContentType string `json:"content_type"`
				Content     string `json:"content"`
			} `json:"messages"`
		}
		if json.Unmarshal(data, &response) != nil {
			return nil, errInvalidResponse
		}
		if !bochaSuccess(response.Code) {
			return nil, errProviderFailure
		}
		if response.Messages == nil {
			return nil, errInvalidResponse
		}
		for _, message := range *response.Messages {
			if message.Type != "source" || message.ContentType != "webpage" {
				continue
			}
			var source map[string]json.RawMessage
			if json.Unmarshal([]byte(message.Content), &source) != nil || source == nil {
				return nil, errInvalidResponse
			}
			if value, ok := source["value"]; ok {
				var pages []bochaPage
				if json.Unmarshal(value, &pages) != nil {
					return nil, errInvalidResponse
				}
				for _, p := range pages {
					results = append(results, p.result())
				}
			} else {
				var page bochaPage
				if json.Unmarshal([]byte(message.Content), &page) != nil {
					return nil, errInvalidResponse
				}
				if page.URL != "" {
					results = append(results, page.result())
				}
			}
		}
	case "exa":
		var response struct {
			Error   json.RawMessage `json:"error"`
			Results *[]struct {
				Title      string   `json:"title"`
				URL        string   `json:"url"`
				Highlights []string `json:"highlights"`
				Text       string   `json:"text"`
				Summary    string   `json:"summary"`
			} `json:"results"`
		}
		if json.Unmarshal(data, &response) != nil || response.Results == nil {
			return nil, errInvalidResponse
		}
		if len(response.Error) > 0 && string(response.Error) != "null" && string(response.Error) != `""` {
			return nil, errProviderFailure
		}
		for _, r := range *response.Results {
			results = append(results, Result{Title: r.Title, URL: r.URL, Description: firstText(strings.Join(r.Highlights, "\n"), r.Text, r.Summary)})
		}
	case "firecrawl":
		var response struct {
			Success *bool `json:"success"`
			Data    *struct {
				Web []Result `json:"web"`
			} `json:"data"`
		}
		if json.Unmarshal(data, &response) != nil || response.Success == nil {
			return nil, errInvalidResponse
		}
		if !*response.Success {
			return nil, errProviderFailure
		}
		if response.Data == nil {
			return nil, errInvalidResponse
		}
		results = response.Data.Web
	}
	return results, nil
}

func bochaSuccess(code json.RawMessage) bool {
	if string(code) == "200" {
		return true
	}
	var value string
	return json.Unmarshal(code, &value) == nil && value == "200"
}

func firstText(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}
