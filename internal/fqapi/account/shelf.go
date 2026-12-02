package account

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"time"
)

func (a *Account) shelfBookIDs(ctx context.Context) ([]string, error) {
	if err := a.requireLogin(); err != nil {
		return nil, err
	}

	q := appQuery()
	q.Set("iid", "0")
	raw, status, err := a.get(ctx, baseWeb+shelfInfoPath+"?"+q.Encode())
	if err != nil {
		return nil, err
	}
	if len(raw) == 0 {
		return nil, &APIError{Status: status, Msg: "书架接口返回空响应（可能登录态已失效）"}
	}

	var jr struct {
		Code *int   `json:"code"`
		Msg  string `json:"message"`
		Data struct {
			Shelf []struct {
				BookID string `json:"book_id"`
			} `json:"book_shelf_info"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &jr); err != nil {
		return nil, &APIError{Status: status, Body: string(raw), Msg: "书架响应解析失败"}
	}
	if status != http.StatusOK || jr.Code == nil || *jr.Code != 0 {
		return nil, &APIError{Status: status, Body: string(raw), Msg: firstNonEmpty(jr.Msg, "获取书架失败")}
	}
	ids := make([]string, 0, len(jr.Data.Shelf))
	for _, book := range jr.Data.Shelf {
		if book.BookID != "" {
			ids = append(ids, book.BookID)
		}
	}
	return ids, nil
}

// HasShelfBook 查询某本书是否在云端书架中。
func (a *Account) HasShelfBook(ctx context.Context, bookID string) (bool, error) {
	ids, err := a.shelfBookIDs(ctx)
	return slices.Contains(ids, bookID), err
}

// AddShelfBook 将书籍加入云端书架。
func (a *Account) AddShelfBook(ctx context.Context, bookID string) error {
	if err := a.requireLogin(); err != nil {
		return err
	}
	q := appQuery()
	q.Set("iid", "0")
	raw, status, err := a.postJSON(ctx, baseWeb+shelfAddPath+"?"+q.Encode(), map[string]any{
		"identify_data": []map[string]any{{
			"book_id": bookID, "book_type": 0, "asterisked": false, "modify_time": time.Now().UnixMilli(),
		}},
		"add_book_source": 0,
	})
	if err != nil {
		return err
	}
	var result struct {
		Code *int `json:"code"`
	}
	if status != http.StatusOK || json.Unmarshal(raw, &result) != nil || result.Code == nil || *result.Code != 0 {
		return &APIError{Status: status, Msg: "番茄书架未确认添加"}
	}
	return nil
}

// VShelf 返回云端书架（含当前章节与阅读进度）。
func (a *Account) VShelf(ctx context.Context) ([]ShelfBook, error) {
	ids, err := a.shelfBookIDs(ctx)
	if err != nil {
		return nil, err
	}
	books := make([]ShelfBook, 0, len(ids))
	if len(ids) == 0 {
		return books, nil
	}
	progress, _ := a.readProgressMap(ctx)

	for _, id := range ids {
		p := progress[id]
		books = append(books, ShelfBook{
			BookID:        id,
			LastReadItem:  p.ItemID,
			ReadTimestamp: p.ReadTimestamp,
		})
	}

	simple := a.bookSimpleInfo(ctx, ids)
	for i := range books {
		if s, ok := simple[books[i].BookID]; ok {
			books[i].Title = s.Title
			books[i].Author = s.Author
			books[i].Cover = s.Cover
			books[i].SerialCount = s.SerialCount
			books[i].CreationState = s.CreationState
		}
	}

	a.fillChapterTitles(ctx, books)
	return books, nil
}

type simpleInfo struct {
	Title         string
	Author        string
	Cover         string
	SerialCount   int
	CreationState string
}

func (a *Account) bookSimpleInfo(ctx context.Context, ids []string) map[string]simpleInfo {
	out := map[string]simpleInfo{}
	raw, _, err := a.postJSON(ctx, baseWeb+"/api/book/simple/info", map[string]any{"book_ids": ids})
	if err != nil || len(raw) == 0 {
		return out
	}
	var jr struct {
		Data struct {
			BookList []struct {
				BookID        string      `json:"book_id"`
				BookName      string      `json:"book_name"`
				AuthorName    string      `json:"author_name"`
				ThumbURL      string      `json:"thumb_url"`
				SerialCount   json.Number `json:"serial_count"`
				CreationState string      `json:"creation_status"`
			} `json:"bookList"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &jr); err != nil {
		return out
	}
	for _, b := range jr.Data.BookList {
		out[b.BookID] = simpleInfo{
			Title:         b.BookName,
			Author:        b.AuthorName,
			Cover:         b.ThumbURL,
			SerialCount:   int(numToInt64(b.SerialCount)),
			CreationState: b.CreationState,
		}
	}
	return out
}

func (a *Account) fillChapterTitles(ctx context.Context, books []ShelfBook) {
	type ref struct {
		BookID string `json:"book_id"`
		ItemID string `json:"item_id"`
	}
	refs := make([]ref, 0, len(books))
	for _, b := range books {
		item := b.LastReadItem
		if item == "" {
			item = "0"
		}
		refs = append(refs, ref{BookID: b.BookID, ItemID: item})
	}
	raw, _, err := a.postJSON(ctx, baseWeb+"/api/bookshelf/multidetail", map[string]any{"books": refs})
	if err != nil || len(raw) == 0 {
		return
	}
	var jr struct {
		Data struct {
			DetailList []struct {
				BookID       string      `json:"book_id"`
				BookName     string      `json:"book_name"`
				AuthorName   string      `json:"author_name"`
				ThumbURL     string      `json:"thumb_url"`
				ItemShowName string      `json:"item_show_title"`
				ItemID       string      `json:"item_id"`
				SerialCount  json.Number `json:"serial_count"`
				CreateState  string      `json:"creation_status"`
			} `json:"detail_list"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &jr); err != nil {
		return
	}
	idx := make(map[string]int, len(books))
	for i, b := range books {
		idx[b.BookID] = i
	}
	for _, d := range jr.Data.DetailList {
		i, ok := idx[d.BookID]
		if !ok {
			continue
		}
		if d.BookName != "" {
			books[i].Title = d.BookName
		}
		if d.AuthorName != "" {
			books[i].Author = d.AuthorName
		}
		if d.ThumbURL != "" {
			books[i].Cover = d.ThumbURL
		}
		books[i].ChapterTitle = d.ItemShowName
		if d.ItemID != "" {
			books[i].LastReadItem = d.ItemID
		}
		if n := int(numToInt64(d.SerialCount)); n > 0 {
			books[i].SerialCount = n
		}
		if d.CreateState != "" {
			books[i].CreationState = d.CreateState
		}
	}
}
