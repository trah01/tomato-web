package fqapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/local/fanqieweb/internal/fqapi/codec"
	"github.com/local/fanqieweb/internal/fqapi/pool"
	"github.com/local/fanqieweb/internal/fqapi/web"
)

const (
	appReadUA         = "com.dragon.read"
	fanqieSDKSearchUA = "com.ss.android.article.news/13400"
	appSearchPath     = "/reading/bookapi/search/tab/v"
	appBookDetailPath = "/reading/bookapi/detail/v"
	appDirectoryPath  = "/reading/bookapi/directory/all_items/v"
)

var fanqieSDKSearch = "https://api.fanqiesdk.com/api/novel/channel/homepage/search/search/v1/"

func appDeviceQuery(extra map[string]string) url.Values {
	q := url.Values{
		"ac": {"wifi"}, "channel": {cnChannel}, "aid": {aid}, "app_name": {appName},
		"version_code": {cnVersionCode}, "version_name": {cnVersionName},
		"device_platform": {devicePlatform}, "os": {"android"}, "ssmix": {"a"},
		"device_type": {"FRD-AL10"}, "device_brand": {"honor"}, "language": {"zh"},
		"os_api": {"28"}, "os_version": {"9"}, "manifest_version_code": {cnVersionCode},
		"resolution": {"1080*1920"}, "dpi": {"480"}, "update_version_code": {cnVersionCode},
		"pv_player": {cnVersionCode}, "need_personal_recommend": {"1"}, "player_so_load": {"1"},
		"is_android_pad_screen": {"0"}, "host_abi": {"arm64-v8a"}, "dragon_device_type": {"phone"},
		"rom_version": {"FRD-AL10+8.0.0.556(C00)"}, "compliance_status": {"0"},
	}
	for k, v := range extra {
		q.Set(k, v)
	}
	return q
}

func (c *Client) appGetWithSession(ctx context.Context, sess *pool.Session, path string, q url.Values) ([]byte, error) {
	dev := deviceFromState(&sess.Device)
	if dev == nil {
		return nil, errors.New("设备未注册")
	}
	q.Set("device_id", dev.DeviceID)
	q.Set("iid", dev.InstallID)

	target := baseAPI + path + "?" + q.Encode()
	hdr := map[string]string{
		"User-Agent":      appReadUA,
		"Accept":          "application/json, text/plain, */*",
		"Accept-Encoding": "gzip",
	}
	for k, v := range c.signForURL(ctx, target, q, "", nil) {
		hdr[k] = v
	}

	raw, status, err := c.doRaw(ctx, http.MethodGet, target, hdr, nil)
	if err != nil {
		return nil, err
	}
	if status >= http.StatusBadRequest {
		return nil, &APIError{Status: status, Body: string(raw), Msg: "App 接口返回错误"}
	}
	if len(raw) == 0 {
		return nil, &APIError{Status: status, Msg: "App 接口返回空响应（可能触发风控）"}
	}
	return raw, nil
}

// AppSearch 通过番茄 App 书城搜索接口查书（无需网页 msToken/a_bogus）。
func (c *Client) AppSearch(ctx context.Context, keyword string) ([]web.SearchResult, error) {
	var results []web.SearchResult
	err := c.withDeviceSession(ctx, 3, func(sess *pool.Session) error {
		q := appDeviceQuery(map[string]string{
			"bookshelf_search_plan": "4", "offset": "0", "user_is_login": "1",
			"bookstore_tab": "2", "passback": "0", "query": keyword, "count": "0",
			"search_source": "1", "clicked_content": "search_history",
			"use_lynx": "false", "use_correct": "true", "tab_type": "1",
			"tab_name": "store", "pad_column_cover": "0",
			"is_first_enter_search": "false", "gender": "2",
		})
		raw, err := c.appGetWithSession(ctx, sess, appSearchPath, q)
		if err != nil {
			return err
		}
		parsed, err := parseAppSearchTabs(raw)
		if err != nil {
			return err
		}
		results = parsed
		return nil
	})
	return results, err
}

// FanqieSDKSearch 通过 api.fanqiesdk.com 搜索，优先使用番茄主站 aid=1967（含完整书库与曾用名索引），
// 失败或无结果时回退头条小说频道 aid=13。
func (c *Client) FanqieSDKSearch(ctx context.Context, keyword string) ([]web.SearchResult, error) {
	openudid := codec.RandHex(16)
	if d := c.Device(); d != nil {
		openudid = d.openUDID()
	}
	res, err := c.fetchSDKSearch(ctx, url.Values{
		"q": {keyword}, "offset": {"0"}, "aid": {aid}, "app_name": {appName},
		"version_code": {cnVersionCode}, "version_name": {cnVersionName},
		"channel": {cnChannel}, "device_platform": {devicePlatform},
		"language": {"zh"}, "openudid": {openudid},
	}, appReadUA)
	if err == nil && len(res) > 0 {
		return res, nil
	}
	res13, err13 := c.fetchSDKSearch(ctx, url.Values{
		"q": {keyword}, "offset": {"0"}, "enterfrom_aid": {""}, "enter_from": {"inner_search"},
		"app_name": {"news_article"}, "version_name": {"7.0.8"}, "app_version": {"7.0.8"},
		"channel": {"tt_huawei2019_yz"}, "version_code": {"708"}, "device_platform": {"android"},
		"parent_enterfrom": {"novel_list"}, "novel_host": {""}, "aid": {"13"},
		"language": {"zh"}, "openudid": {openudid},
	}, fanqieSDKSearchUA)
	if err13 == nil && len(res13) > 0 {
		return res13, nil
	}
	if err != nil {
		return nil, err
	}
	return res13, err13
}

func (c *Client) fetchSDKSearch(ctx context.Context, q url.Values, ua string) ([]web.SearchResult, error) {
	target := fanqieSDKSearch + "?" + q.Encode()
	hdr := map[string]string{
		"User-Agent":      ua,
		"Accept":          "application/json, text/plain, */*",
		"Accept-Encoding": "gzip",
	}
	for k, v := range c.signForURL(ctx, target, q, "", nil) {
		hdr[k] = v
	}
	raw, status, err := c.doRaw(ctx, http.MethodGet, target, hdr, nil)
	if err != nil {
		return nil, err
	}
	if status >= http.StatusBadRequest {
		return nil, &APIError{Status: status, Body: string(raw), Msg: "SDK 搜索接口返回错误"}
	}
	if len(raw) == 0 {
		return nil, &APIError{Status: status, Msg: "SDK 搜索接口返回空响应"}
	}
	return parseFanqieSDKSearch(codec.StripControlChars(raw))
}

func parseAppSearchTabs(raw []byte) ([]web.SearchResult, error) {
	var env struct {
		Code       int         `json:"code"`
		SearchTabs []searchTab `json:"search_tabs"`
		Data       struct {
			SearchTabs []searchTab `json:"search_tabs"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		return nil, &APIError{Body: string(raw), Msg: "App 搜索响应解析失败"}
	}
	if env.Code != 0 {
		return nil, &APIError{Body: string(raw), Msg: fmt.Sprintf("App 搜索返回 code=%d", env.Code)}
	}
	tabs := env.SearchTabs
	if len(tabs) == 0 {
		tabs = env.Data.SearchTabs
	}
	ordered := make([]searchTab, 0, len(tabs))
	for _, tab := range tabs {
		if int(tab.TabType) == 3 || tab.Title == "书籍" {
			ordered = append([]searchTab{tab}, ordered...)
		} else {
			ordered = append(ordered, tab)
		}
	}
	seen := make(map[string]bool)
	out := make([]web.SearchResult, 0)
	for _, tab := range ordered {
		for _, item := range tab.Data {
			for _, b := range item.BookData {
				id := strings.TrimSpace(string(b.BookID))
				if id == "" || seen[id] {
					continue
				}
				seen[id] = true
				out = append(out, b.toSearchResult())
			}
		}
		if len(out) > 0 {
			break
		}
	}
	return out, nil
}

func parseFanqieSDKSearch(raw []byte) ([]web.SearchResult, error) {
	var env struct {
		Code int `json:"code"`
		Data struct {
			RetData []appSearchBook `json:"ret_data"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		return nil, &APIError{Body: string(raw), Msg: "SDK 搜索响应解析失败"}
	}
	if env.Code != 0 {
		return nil, &APIError{Body: string(raw), Msg: fmt.Sprintf("SDK 搜索返回 code=%d", env.Code)}
	}
	seen := make(map[string]bool)
	textOnly := make([]web.SearchResult, 0, len(env.Data.RetData))
	all := make([]web.SearchResult, 0, len(env.Data.RetData))
	for _, b := range env.Data.RetData {
		id := strings.TrimSpace(string(b.BookID))
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		item := b.toSearchResult()
		all = append(all, item)
		if !b.isNonText() {
			textOnly = append(textOnly, item)
		}
	}
	if len(textOnly) > 0 {
		return textOnly, nil
	}
	return all, nil
}

// AppBookMeta 通过 App 详情接口取书名与作者（带设备轮询与异常切换）。
func (c *Client) AppBookMeta(ctx context.Context, bookID string) (title, author string, err error) {
	err = c.withDeviceSession(ctx, 3, func(sess *pool.Session) error {
		q := appDeviceQuery(map[string]string{"book_id": bookID})
		raw, err := c.appGetWithSession(ctx, sess, appBookDetailPath, q)
		if err != nil {
			return err
		}
		var payload struct {
			Code int         `json:"code"`
			Data appBookInfo `json:"data"`
		}
		if err := json.Unmarshal(raw, &payload); err != nil {
			return &APIError{Body: string(raw), Msg: "App 书籍详情解析失败"}
		}
		if payload.Code != 0 {
			return &APIError{Body: string(raw), Msg: fmt.Sprintf("App 书籍详情返回 code=%d", payload.Code)}
		}
		title = firstNonEmpty(string(payload.Data.BookName), string(payload.Data.Title))
		author = string(payload.Data.Author)
		return nil
	})
	return title, author, err
}

// AppBookDirectory 通过 App 目录接口取书籍信息与章节列表。
func (c *Client) AppBookDirectory(ctx context.Context, bookID string) (*web.Book, error) {
	book := &web.Book{BookID: bookID}
	err := c.withDeviceSession(ctx, 3, func(sess *pool.Session) error {
		q := appDeviceQuery(map[string]string{
			"book_type": "0", "item_data_list_md5": "", "catalog_data_md5": "",
			"book_id": bookID, "book_info_md5": "", "need_version": "true",
			"need_book_info": "1", "tab_type": "0",
		})
		raw, err := c.appGetWithSession(ctx, sess, appDirectoryPath, q)
		if err != nil {
			return err
		}
		var payload struct {
			Code int `json:"code"`
			Data struct {
				BookInfo              *appBookInfo         `json:"book_info"`
				ItemDataList          []appDirectoryItem   `json:"item_data_list"`
				ChapterListWithVolume [][]appDirectoryItem `json:"chapterListWithVolume"`
			} `json:"data"`
		}
		if err := json.Unmarshal(raw, &payload); err != nil {
			return &APIError{Body: string(raw), Msg: "App 目录解析失败"}
		}
		if payload.Code != 0 {
			return &APIError{Body: string(raw), Msg: fmt.Sprintf("App 目录返回 code=%d", payload.Code)}
		}

		book.Title, book.Author = "", ""
		if bi := payload.Data.BookInfo; bi != nil {
			book.Title = firstNonEmpty(string(bi.BookName), string(bi.Title))
			book.Author = string(bi.Author)
		}
		book.Chapters = book.Chapters[:0]
		seen := make(map[string]bool)
		appendItems := func(items []appDirectoryItem) {
			for _, item := range items {
				id := firstNonEmpty(string(item.ItemID), string(item.ItemIDAlt), string(item.ChapterID))
				if id == "" || seen[id] {
					continue
				}
				seen[id] = true
				t := firstNonEmpty(string(item.Title), string(item.ChapterTitle), string(item.ItemTitle), string(item.Name))
				book.Chapters = append(book.Chapters, web.ChapterMeta{
					ItemID: id,
					Title:  t,
					Index:  len(book.Chapters) + 1,
					Locked: item.locked(),
				})
			}
		}
		appendItems(payload.Data.ItemDataList)
		for _, volume := range payload.Data.ChapterListWithVolume {
			appendItems(volume)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return book, nil
}

// BookInfo 取书籍信息与目录：优先免签网页端，网页端缺失时自动回退 App 端。
func (c *Client) BookInfo(ctx context.Context, bookID string) (*web.Book, error) {
	webBook, webErr := c.web.BookInfo(ctx, bookID)
	if webErr == nil && webBook != nil && len(webBook.Chapters) > 0 {
		if webBook.Title == "" {
			if title, author, err := c.web.FetchBookMeta(ctx, bookID); err == nil && title != "" {
				webBook.Title, webBook.Author = title, author
			} else if title, author, err := c.AppBookMeta(ctx, bookID); err == nil && title != "" {
				webBook.Title, webBook.Author = title, author
			}
		}
		return webBook, nil
	}

	appBook, appErr := c.AppBookDirectory(ctx, bookID)
	if appErr == nil && appBook != nil {
		if appBook.Title == "" {
			if title, author, err := c.AppBookMeta(ctx, bookID); err == nil && title != "" {
				appBook.Title, appBook.Author = title, author
			} else if title, author, err := c.web.FetchBookMeta(ctx, bookID); err == nil && title != "" {
				appBook.Title, appBook.Author = title, author
			}
		}
		if len(appBook.Chapters) > 0 || appBook.Title != "" {
			return appBook, nil
		}
		appErr = errors.New("目录为空")
	}

	if webBook != nil && len(webBook.Chapters) > 0 {
		return webBook, nil
	}
	webReason := "目录为空"
	if webErr != nil {
		webReason = webErr.Error()
	}
	return nil, fmt.Errorf("网页目录: %s / App 目录: %v", webReason, appErr)
}

type searchTab struct {
	Title   string        `json:"title"`
	TabType codec.FlexInt `json:"tab_type"`
	Data    []tabCell     `json:"data"`
}

type tabCell struct {
	BookData []appSearchBook `json:"book_data"`
}

type appSearchBook struct {
	BookID           codec.FlexString `json:"book_id"`
	BookName         codec.FlexString `json:"book_name"`
	Title            codec.FlexString `json:"title"`
	Author           codec.FlexString `json:"author"`
	Abstract         codec.FlexString `json:"abstract"`
	ThumbURL         codec.FlexString `json:"thumb_url"`
	ExpandThumbURL   codec.FlexString `json:"expand_thumb_url"`
	Category         codec.FlexString `json:"category"`
	PureCategoryTags codec.FlexString `json:"pure_category_tags"`
	WordNumber       codec.FlexInt    `json:"word_number"`
	WordCount        codec.FlexInt    `json:"word_count"`
	ReadCount        codec.FlexInt    `json:"read_count"`
	CreationStatus   codec.FlexInt    `json:"creation_status"`
	Genre            codec.FlexString `json:"genre"`
	LastChapterTitle codec.FlexString `json:"last_chapter_title"`
}

// isNonText 识别听书(4)、漫画(2)、话题(3)、漫剧/短剧(>=100)等非文字作品。
func (b appSearchBook) isNonText() bool {
	g := strings.TrimSpace(string(b.Genre))
	if g == "" || g == "0" || g == "1" || g == "6" {
		return false
	}
	return g == "2" || g == "3" || g == "4" || len(g) >= 3
}

func (b appSearchBook) toSearchResult() web.SearchResult {
	wc := int(b.WordNumber)
	if wc == 0 {
		wc = int(b.WordCount)
	}
	cat := codec.CleanHTMLText(firstNonEmpty(string(b.Category), string(b.PureCategoryTags)))
	return web.SearchResult{
		BookID:    strings.TrimSpace(string(b.BookID)),
		Title:     codec.CleanHTMLText(firstNonEmpty(string(b.BookName), string(b.Title))),
		Author:    codec.CleanHTMLText(string(b.Author)),
		Thumb:     firstNonEmpty(string(b.ThumbURL), string(b.ExpandThumbURL)),
		Abstract:  codec.CleanHTMLText(string(b.Abstract)),
		Category:  cat,
		WordCount: wc,
		ReadCount: int(b.ReadCount),
		Status:    int(b.CreationStatus),
		LastTitle: codec.CleanHTMLText(string(b.LastChapterTitle)),
	}
}

type appBookInfo struct {
	BookName codec.FlexString `json:"book_name"`
	Title    codec.FlexString `json:"title"`
	Author   codec.FlexString `json:"author"`
}

type appDirectoryItem struct {
	ItemID       codec.FlexString `json:"item_id"`
	ItemIDAlt    codec.FlexString `json:"itemId"`
	ChapterID    codec.FlexString `json:"chapter_id"`
	Title        codec.FlexString `json:"title"`
	ChapterTitle codec.FlexString `json:"chapter_title"`
	ItemTitle    codec.FlexString `json:"item_title"`
	Name         codec.FlexString `json:"name"`
	Locked       codec.FlexBool   `json:"is_chapter_lock"`
	LockedAlt    codec.FlexBool   `json:"isChapterLock"`
}

func (i appDirectoryItem) locked() bool {
	return bool(i.Locked) || bool(i.LockedAlt)
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}
