package web

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"

	"github.com/local/fanqieweb/internal/fqapi/codec"
)

// SearchResult 搜索结果。
type SearchResult struct {
	BookID    string `json:"bookId"`
	Title     string `json:"title"`
	Author    string `json:"author"`
	Thumb     string `json:"thumb"`
	Abstract  string `json:"abstract"`
	Category  string `json:"category"`
	WordCount int    `json:"wordCount"`
	ReadCount int    `json:"readCount"`
	Status    int    `json:"status"`
	LastTitle string `json:"lastTitle"`
}

// Search 通过网页端搜索接口查书（匿名兜底）。
func (c *Client) Search(ctx context.Context, keyword string) ([]SearchResult, error) {
	q := url.Values{}
	q.Set("filter", "127,127,127,127")
	q.Set("page_count", "10")
	q.Set("page_index", "0")
	q.Set("query_type", "0")
	q.Set("query_word", keyword)

	u := c.baseURL + "/api/author/search/search_book/v1?" + q.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", BrowserUA)
	req.Header.Set("Referer", c.baseURL+"/")
	req.Header.Set("Accept", "application/json, text/plain, */*")

	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	raw, _ := io.ReadAll(resp.Body)
	if len(raw) == 0 {
		return nil, &APIError{Status: resp.StatusCode, Msg: "搜索接口返回空响应（需 msToken/a_bogus 签名，或触发风控）"}
	}
	return ParseSearch(raw)
}

// ParseSearch 解析搜索接口原始响应，供外部会话复用。
func ParseSearch(raw []byte) ([]SearchResult, error) {
	var payload searchPayload
	if err := json.Unmarshal(raw, &payload); err != nil {
		return nil, &APIError{Body: string(raw), Msg: "搜索结果解析失败"}
	}
	if payload.Code != 0 {
		return nil, &APIError{Body: string(raw), Msg: "搜索接口返回错误码"}
	}
	return payload.toResults(), nil
}

func (p searchPayload) toResults() []SearchResult {
	out := make([]SearchResult, 0, len(p.Data.SearchBookDataList))
	for _, b := range p.Data.SearchBookDataList {
		thumb := b.ThumbURL
		if thumb == "" {
			thumb = thumbFromURI(b.ThumbURI)
		}
		out = append(out, SearchResult{
			BookID:    b.BookID,
			Title:     codec.CleanHTMLText(b.BookName),
			Author:    codec.CleanHTMLText(b.Author),
			Thumb:     thumb,
			Abstract:  codec.CleanHTMLText(b.BookAbstract),
			Category:  codec.CleanHTMLText(b.Category),
			WordCount: b.WordCount,
			ReadCount: b.ReadCount,
			Status:    b.CreationStatus,
			LastTitle: codec.CleanHTMLText(b.LastChapterTitle),
		})
	}
	return out
}

type searchPayload struct {
	Code int `json:"code"`
	Data struct {
		SearchBookDataList []struct {
			Author           string `json:"author"`
			BookAbstract     string `json:"book_abstract"`
			BookID           string `json:"book_id"`
			BookName         string `json:"book_name"`
			Category         string `json:"category"`
			CreationStatus   int    `json:"creation_status"`
			LastChapterTitle string `json:"last_chapter_title"`
			ReadCount        int    `json:"read_count"`
			ThumbURI         string `json:"thumb_uri"`
			ThumbURL         string `json:"thumb_url"`
			WordCount        int    `json:"word_count"`
		} `json:"search_book_data_list"`
	} `json:"data"`
}

func thumbFromURI(uri string) string {
	if uri == "" {
		return ""
	}
	return "https://p3-reading-sign.fqnovelpic.com/" + uri + "~tplv-resize:200:260.image"
}
