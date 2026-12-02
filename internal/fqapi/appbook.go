package fqapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/local/fanqieweb/internal/fqapi/pool"
	"github.com/local/fanqieweb/internal/fqapi/web"
)

const (
	appReadUA         = "com.dragon.read"
	appBookDetailPath = "/reading/bookapi/detail/v"
	appDirectoryPath  = "/reading/bookapi/directory/all_items/v"
)

func appDeviceQuery() url.Values {
	q := url.Values{}
	q.Set("ac", "wifi")
	q.Set("channel", "xiaomi_1967_64")
	q.Set("aid", aid)
	q.Set("app_name", appName)
	q.Set("version_code", versionCode)
	q.Set("version_name", "6.8.1.32")
	q.Set("device_platform", devicePlatform)
	q.Set("os", "android")
	q.Set("ssmix", "a")
	q.Set("device_type", "FRD-AL10")
	q.Set("device_brand", "honor")
	q.Set("language", "zh")
	q.Set("os_api", "28")
	q.Set("os_version", "9")
	q.Set("manifest_version_code", versionCode)
	q.Set("resolution", "1080*1920")
	q.Set("dpi", "480")
	q.Set("update_version_code", updateVersionCd)
	q.Set("pv_player", updateVersionCd)
	q.Set("need_personal_recommend", "1")
	q.Set("player_so_load", "1")
	q.Set("is_android_pad_screen", "0")
	q.Set("host_abi", "arm64-v8a")
	q.Set("dragon_device_type", "phone")
	q.Set("rom_version", "FRD-AL10+8.0.0.556(C00)")
	q.Set("compliance_status", "0")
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
	if ck := dev.Cookie(); ck != "" {
		hdr["Cookie"] = ck
	}
	for k, v := range c.signForURL(ctx, target, q, dev.Cookie(), nil) {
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

// AppBookMeta 通过 App 详情接口取书名与作者（带设备轮询与异常切换）。
func (c *Client) AppBookMeta(ctx context.Context, bookID string) (title, author string, err error) {
	err = c.withDeviceSession(ctx, 3, func(sess *pool.Session) error {
		q := appDeviceQuery()
		q.Set("book_id", bookID)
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
		q := appDeviceQuery()
		q.Set("book_type", "0")
		q.Set("item_data_list_md5", "")
		q.Set("catalog_data_md5", "")
		q.Set("book_id", bookID)
		q.Set("book_info_md5", "")
		q.Set("need_version", "true")
		q.Set("need_book_info", "1")
		q.Set("tab_type", "0")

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

type flexString string

func (s *flexString) UnmarshalJSON(b []byte) error {
	if len(b) == 0 || string(b) == "null" {
		*s = ""
		return nil
	}
	if b[0] == '"' {
		var v string
		if err := json.Unmarshal(b, &v); err != nil {
			return err
		}
		*s = flexString(v)
		return nil
	}
	*s = flexString(strings.TrimSpace(string(b)))
	return nil
}

type flexBool bool

func (b *flexBool) UnmarshalJSON(data []byte) error {
	s := strings.Trim(string(data), `"`)
	*b = flexBool(s == "true" || s == "1")
	return nil
}

type appBookInfo struct {
	BookName flexString `json:"book_name"`
	Title    flexString `json:"title"`
	Author   flexString `json:"author"`
}

type appDirectoryItem struct {
	ItemID       flexString `json:"item_id"`
	ItemIDAlt    flexString `json:"itemId"`
	ChapterID    flexString `json:"chapter_id"`
	Title        flexString `json:"title"`
	ChapterTitle flexString `json:"chapter_title"`
	ItemTitle    flexString `json:"item_title"`
	Name         flexString `json:"name"`
	Locked       flexBool   `json:"is_chapter_lock"`
	LockedAlt    flexBool   `json:"isChapterLock"`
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
