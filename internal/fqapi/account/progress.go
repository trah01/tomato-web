package account

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"time"
)

type progressRec struct {
	BookID        string      `json:"book_id"`
	ItemID        string      `json:"item_id"`
	ReadTimestamp json.Number `json:"read_timestamp"`
}

func (a *Account) readProgressMap(ctx context.Context) (map[string]Progress, error) {
	out := map[string]Progress{}
	raw, status, err := a.get(ctx, baseWeb+progressPath)
	if err != nil {
		return nil, err
	}
	var jr struct {
		Code *int          `json:"code"`
		Data []progressRec `json:"data"`
	}
	if err := json.Unmarshal(raw, &jr); err != nil || jr.Code == nil || *jr.Code != 0 {
		return nil, &APIError{Status: status, Msg: "读取云端阅读进度失败"}
	}
	for _, p := range jr.Data {
		if p.BookID == "" {
			continue
		}
		out[p.BookID] = Progress{
			BookID:        p.BookID,
			ItemID:        p.ItemID,
			ReadTimestamp: numToInt64(p.ReadTimestamp),
		}
	}
	return out, nil
}

// ReadProgress 返回按最近阅读时间倒序排列的云端进度列表。
func (a *Account) ReadProgress(ctx context.Context) ([]Progress, error) {
	if err := a.requireLogin(); err != nil {
		return nil, err
	}
	m, err := a.readProgressMap(ctx)
	if err != nil {
		return nil, err
	}
	list := make([]Progress, 0, len(m))
	for _, p := range m {
		list = append(list, p)
	}
	sort.Slice(list, func(i, j int) bool {
		return list[i].ReadTimestamp > list[j].ReadTimestamp
	})
	return list, nil
}

// ReadHistory 返回按最近阅读时间排列的书籍与当前章节。
func (a *Account) ReadHistory(ctx context.Context) ([]ShelfBook, error) {
	progress, err := a.ReadProgress(ctx)
	if err != nil {
		return nil, err
	}
	books := make([]ShelfBook, 0, len(progress))
	for _, p := range progress {
		if p.ItemID != "" && p.ItemID != "0" {
			books = append(books, ShelfBook{BookID: p.BookID, LastReadItem: p.ItemID, ReadTimestamp: p.ReadTimestamp})
		}
	}
	if len(books) != 0 {
		a.fillChapterTitles(ctx, books)
	}
	var missing []string
	for _, book := range books {
		if book.Title == "" {
			missing = append(missing, book.BookID)
		}
	}
	if len(missing) != 0 {
		info := a.bookSimpleInfo(ctx, missing)
		for i := range books {
			if books[i].Title == "" {
				book := info[books[i].BookID]
				books[i].Title, books[i].Author, books[i].Cover = book.Title, book.Author, book.Cover
			}
		}
	}
	return books, nil
}

// UpdateProgress 把阅读进度上报到番茄云端。
func (a *Account) UpdateProgress(ctx context.Context, bookID, itemID string, order int) error {
	if err := a.requireLogin(); err != nil {
		return err
	}
	if bookID == "" || itemID == "" {
		return fmt.Errorf("缺少 bookId 或 itemId")
	}
	body := map[string]any{
		"book_id":        bookID,
		"item_id":        itemID,
		"read_progress":  order,
		"index":          order,
		"read_timestamp": time.Now().Unix(),
		"genre_type":     0,
	}
	raw, status, err := a.postJSON(ctx, baseWeb+updateProgPath, body)
	if err != nil {
		return err
	}
	var jr struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	}
	if len(raw) > 0 && json.Unmarshal(raw, &jr) == nil && jr.Code != 0 {
		return &APIError{Status: status, Body: string(raw), Msg: firstNonEmpty(jr.Message, "进度上报失败")}
	}
	return nil
}
