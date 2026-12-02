package web

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
)

// ChapterMeta 章节元信息。
type ChapterMeta struct {
	ItemID string `json:"itemId"`
	Title  string `json:"title"`
	Index  int    `json:"index"`
	Locked bool   `json:"locked"`
}

// Book 包含书籍元信息与目录。
type Book struct {
	BookID   string        `json:"bookId"`
	Title    string        `json:"title"`
	Author   string        `json:"author"`
	Chapters []ChapterMeta `json:"chapters"`
}

var (
	reBookName   = regexp.MustCompile(`"bookName"\s*:\s*"([^"]+)"`)
	reAuthorName = regexp.MustCompile(`class="author-name-text"[^>]*>([^<]+)<`)
	reH1         = regexp.MustCompile(`(?s)<h1[^>]*>(.*?)</h1>`)
	reTag        = regexp.MustCompile(`<[^>]+>`)
)

// BookInfo 通过网页接口取书籍元信息与目录（免签）。
func (c *Client) BookInfo(ctx context.Context, bookID string) (*Book, error) {
	u := c.baseURL + "/api/reader/directory/detail?bookId=" + url.QueryEscape(bookID)
	var jr struct {
		Data struct {
			BookName              string `json:"bookName"`
			Author                string `json:"author"`
			ChapterListWithVolume [][]struct {
				ItemID        string `json:"itemId"`
				Title         string `json:"title"`
				IsChapterLock bool   `json:"isChapterLock"`
			} `json:"chapterListWithVolume"`
		} `json:"data"`
	}
	if err := c.getJSON(ctx, u, &jr); err != nil {
		return nil, err
	}
	book := &Book{BookID: bookID, Title: jr.Data.BookName, Author: jr.Data.Author}
	idx := 1
	for _, vol := range jr.Data.ChapterListWithVolume {
		for _, ch := range vol {
			book.Chapters = append(book.Chapters, ChapterMeta{
				ItemID: ch.ItemID,
				Title:  ch.Title,
				Index:  idx,
				Locked: ch.IsChapterLock,
			})
			idx++
		}
	}
	return book, nil
}

// Directory 通过网页接口取目录（免签）。
func (c *Client) Directory(ctx context.Context, bookID string) ([]ChapterMeta, error) {
	b, err := c.BookInfo(ctx, bookID)
	if err != nil {
		return nil, err
	}
	return b.Chapters, nil
}

// FetchBookMeta 从书籍详情页抓书名与作者（免签）。
func (c *Client) FetchBookMeta(ctx context.Context, bookID string) (title, author string, err error) {
	u := c.baseURL + "/page/" + bookID
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return "", "", err
	}
	req.Header.Set("User-Agent", BrowserUA)
	req.Header.Set("Referer", c.baseURL+"/")

	resp, err := c.http.Do(req)
	if err != nil {
		return "", "", err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	html := string(raw)

	if m := reBookName.FindStringSubmatch(html); len(m) > 1 {
		title = strings.TrimSpace(m[1])
	}
	if title == "" {
		if m := reH1.FindStringSubmatch(html); len(m) > 1 {
			title = strings.TrimSpace(reTag.ReplaceAllString(m[1], ""))
		}
	}
	if m := reAuthorName.FindStringSubmatch(html); len(m) > 1 {
		author = strings.TrimSpace(m[1])
	}
	return title, author, nil
}

// Chapter 尝试直接从网页接口取章节（免费章可用，付费章会被截断）。
func (c *Client) Chapter(ctx context.Context, itemID string) (string, bool, error) {
	u := c.baseURL + "/api/reader/full?itemId=" + url.QueryEscape(itemID)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return "", false, err
	}
	req.Header.Set("User-Agent", BrowserUA)
	req.Header.Set("Referer", c.baseURL+"/reader/"+url.QueryEscape(itemID))
	req.Header.Set("Accept", "application/json, text/plain, */*")
	if ck := c.Cookie(); ck != "" {
		req.Header.Set("Cookie", ck)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return "", false, err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)

	var jr struct {
		Code int `json:"code"`
		Data struct {
			ChapterData struct {
				Content       string `json:"content"`
				IsChapterLock bool   `json:"isChapterLock"`
			} `json:"chapterData"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &jr); err != nil {
		return "", false, &APIError{Status: resp.StatusCode, Body: string(raw), Msg: "网页章节解析失败"}
	}
	cd := jr.Data.ChapterData
	return cd.Content, cd.IsChapterLock, nil
}

func (c *Client) getJSON(ctx context.Context, u string, v any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", BrowserUA)
	req.Header.Set("Referer", c.baseURL+"/")
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if err := json.Unmarshal(raw, v); err != nil {
		return &APIError{Status: resp.StatusCode, Body: string(raw), Msg: "JSON 解析失败"}
	}
	return nil
}
