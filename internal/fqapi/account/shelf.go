package account

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"time"
)

const multidetailBatchSize = 50

type shelfEntry struct {
	BookID        string
	Progress      Progress
	HasProgressID bool
}

func (a *Account) shelfEntries(ctx context.Context) ([]shelfEntry, error) {
	if err := a.requireLogin(); err != nil {
		return nil, err
	}

	q := appQuery()
	q.Set("iid", "0")
	raw, status, err := a.get(ctx, a.endpoint(shelfInfoPath)+"?"+q.Encode())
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
				BookID         string      `json:"book_id"`
				ItemID         string      `json:"item_id"`
				LastReadItemID string      `json:"last_read_item_id"`
				ReadTimestamp  json.Number `json:"read_timestamp"`
				ReadTime       json.Number `json:"read_time"`
			} `json:"book_shelf_info"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &jr); err != nil {
		return nil, &APIError{Status: status, Body: string(raw), Msg: "书架响应解析失败"}
	}
	if status != http.StatusOK || jr.Code == nil || *jr.Code != 0 {
		return nil, &APIError{Status: status, Body: string(raw), Msg: firstNonEmpty(jr.Msg, "获取书架失败")}
	}
	entries := make([]shelfEntry, 0, len(jr.Data.Shelf))
	for _, book := range jr.Data.Shelf {
		if book.BookID == "" {
			continue
		}
		itemID := firstNonEmpty(book.LastReadItemID, book.ItemID)
		ts := NormalizeTimestampSec(numToInt64(book.ReadTimestamp))
		if ts == 0 {
			ts = NormalizeTimestampSec(numToInt64(book.ReadTime))
		}
		entries = append(entries, shelfEntry{
			BookID:        book.BookID,
			HasProgressID: validItemID(itemID),
			Progress:      Progress{BookID: book.BookID, ItemID: itemID, ReadTimestamp: ts},
		})
	}
	return entries, nil
}

func (a *Account) shelfBookIDs(ctx context.Context) ([]string, error) {
	entries, err := a.shelfEntries(ctx)
	if err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(entries))
	for _, e := range entries {
		ids = append(ids, e.BookID)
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
	raw, status, err := a.postJSON(ctx, a.endpoint(shelfAddPath)+"?"+q.Encode(), map[string]any{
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
	books, _, err := a.VShelfWithLocal(ctx, nil)
	return books, err
}

// VShelfWithLocal 返回与本地历史 Diff 合并后的云端书架。
func (a *Account) VShelfWithLocal(ctx context.Context, locals []LocalRecord) ([]ShelfBook, []DiffDecision, error) {
	entries, err := a.shelfEntries(ctx)
	if err != nil {
		return nil, nil, err
	}
	books := make([]ShelfBook, 0, len(entries))
	if len(entries) == 0 {
		return books, nil, nil
	}
	progress, _ := a.readProgressMap(ctx)
	localMap := indexLocalRecords(locals)

	ids := make([]string, 0, len(entries))
	decisions := make([]DiffDecision, 0, len(entries))
	for _, entry := range entries {
		ids = append(ids, entry.BookID)
		cloudProg := progress[entry.BookID]
		if entry.HasProgressID && shouldReplaceProgress(cloudProg, entry.Progress) {
			cloudProg = entry.Progress
		}
		loc := localMap[entry.BookID]
		d := DiffBookProgress(cloudProg, loc)
		if d.Winner != "none" {
			decisions = append(decisions, d)
		}
		sb := ShelfBook{
			BookID:        entry.BookID,
			LastReadItem:  d.ItemID,
			ReadTimestamp: d.ReadTimestamp,
		}
		if d.Winner == "local" || d.Winner == "same" {
			sb.ChapterTitle = loc.ChapterTitle
		}
		books = append(books, sb)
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
	a.backfillNewerLocal(ctx, decisions)
	return books, decisions, nil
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
	raw, _, err := a.postJSON(ctx, a.endpoint("/api/book/simple/info"), map[string]any{"book_ids": ids})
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
	idx := make(map[string]int, len(books))
	for i, b := range books {
		idx[b.BookID] = i
	}
	for start := 0; start < len(books); start += multidetailBatchSize {
		end := start + multidetailBatchSize
		if end > len(books) {
			end = len(books)
		}
		a.fillChapterTitlesBatch(ctx, books, books[start:end], idx)
	}
}

func (a *Account) fillChapterTitlesBatch(ctx context.Context, all []ShelfBook, batch []ShelfBook, idx map[string]int) {
	type ref struct {
		BookID string `json:"book_id"`
		ItemID string `json:"item_id"`
	}
	refs := make([]ref, 0, len(batch))
	for _, b := range batch {
		item := b.LastReadItem
		if !validItemID(item) {
			item = "0"
		}
		refs = append(refs, ref{BookID: b.BookID, ItemID: item})
	}
	raw, _, err := a.postJSON(ctx, a.endpoint("/api/bookshelf/multidetail"), map[string]any{"books": refs})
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
	for _, d := range jr.Data.DetailList {
		i, ok := idx[d.BookID]
		if !ok {
			continue
		}
		if d.BookName != "" {
			all[i].Title = d.BookName
		}
		if d.AuthorName != "" {
			all[i].Author = d.AuthorName
		}
		if d.ThumbURL != "" {
			all[i].Cover = d.ThumbURL
		}
		// 仅当书籍确有已读章节时填充章节名，避免未读书籍被 multidetail 误标为最新连载章或 "0"
		if validItemID(all[i].LastReadItem) && d.ItemShowName != "" {
			all[i].ChapterTitle = d.ItemShowName
		}
		if n := int(numToInt64(d.SerialCount)); n > 0 {
			all[i].SerialCount = n
		}
		if d.CreateState != "" {
			all[i].CreationState = d.CreateState
		}
	}
}
