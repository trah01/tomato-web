package account

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"time"
)

const (
	msTimestampThreshold = 100_000_000_000 // 区分秒级与毫秒级 Unix 时间戳的阈值
	maxBackfillUploads   = 10              // 单次历史 Diff 最多自动补传云端的条数，避免触发上游限流
)

type progressRec struct {
	BookID        string      `json:"book_id"`
	ItemID        string      `json:"item_id"`
	ReadTimestamp json.Number `json:"read_timestamp"`
}

// LocalRecord 表示设备本地缓存的单本书阅读记录，用于与云端记录做双向 Diff。
type LocalRecord struct {
	BookID        string `json:"bookId"`
	ItemID        string `json:"itemId"`
	Index         int    `json:"index"`
	ReadTimestamp int64  `json:"readTimestamp"`
	SyncedItemID  string `json:"syncedItemId,omitempty"`
	Title         string `json:"title,omitempty"`
	Author        string `json:"author,omitempty"`
	Cover         string `json:"cover,omitempty"`
	ChapterTitle  string `json:"chapterTitle,omitempty"`
}

// DiffDecision 描述单本书云端（手机/其他端）与本地（当前设备）历史记录的 Diff 结果。
type DiffDecision struct {
	BookID        string `json:"bookId"`
	Winner        string `json:"winner"` // "cloud" | "local" | "same" | "none"
	ItemID        string `json:"itemId"`
	Index         int    `json:"index"`
	ReadTimestamp int64  `json:"readTimestamp"` // Unix 秒
	NeedUpload    bool   `json:"needUpload"`    // 本地记录更新，需回写云端
}

// NormalizeTimestampSec 将秒或毫秒 Unix 时间戳统一归一化为秒。
func NormalizeTimestampSec(ts int64) int64 {
	if ts <= 0 {
		return 0
	}
	if ts >= msTimestampThreshold {
		return ts / 1000
	}
	return ts
}

func validItemID(id string) bool {
	return id != "" && id != "0"
}

func shouldReplaceProgress(prev, next Progress) bool {
	prevValid := validItemID(prev.ItemID)
	nextValid := validItemID(next.ItemID)
	if prevValid != nextValid {
		return nextValid
	}
	return next.ReadTimestamp > prev.ReadTimestamp
}

// DiffBookProgress 对比云端与本地单本书阅读进度，选出最新记录。
// 若本地记录带 SyncedItemID（三路合并基线），可消除双端系统时钟偏差导致的误判。
func DiffBookProgress(cloud Progress, local LocalRecord) DiffDecision {
	bookID := firstNonEmpty(cloud.BookID, local.BookID)
	cValid := validItemID(cloud.ItemID)
	lValid := validItemID(local.ItemID)
	cTs := NormalizeTimestampSec(cloud.ReadTimestamp)
	lTs := NormalizeTimestampSec(local.ReadTimestamp)

	switch {
	case !cValid && !lValid:
		return DiffDecision{BookID: bookID, Winner: "none", Index: -1}
	case cValid && !lValid:
		return DiffDecision{BookID: bookID, Winner: "cloud", ItemID: cloud.ItemID, Index: -1, ReadTimestamp: cTs}
	case !cValid && lValid:
		return DiffDecision{
			BookID: bookID, Winner: "local", ItemID: local.ItemID,
			Index: local.Index, ReadTimestamp: lTs, NeedUpload: true,
		}
	case cloud.ItemID == local.ItemID:
		ts := cTs
		if lTs > ts {
			ts = lTs
		}
		return DiffDecision{
			BookID: bookID, Winner: "same", ItemID: cloud.ItemID,
			Index: local.Index, ReadTimestamp: ts,
		}
	}

	if validItemID(local.SyncedItemID) {
		if local.ItemID == local.SyncedItemID && cloud.ItemID != local.SyncedItemID {
			return DiffDecision{BookID: bookID, Winner: "cloud", ItemID: cloud.ItemID, Index: -1, ReadTimestamp: cTs}
		}
		if cloud.ItemID == local.SyncedItemID && local.ItemID != local.SyncedItemID {
			return DiffDecision{
				BookID: bookID, Winner: "local", ItemID: local.ItemID,
				Index: local.Index, ReadTimestamp: lTs, NeedUpload: true,
			}
		}
	}

	if cTs > 0 && lTs > 0 {
		if lTs > cTs {
			return DiffDecision{
				BookID: bookID, Winner: "local", ItemID: local.ItemID,
				Index: local.Index, ReadTimestamp: lTs, NeedUpload: true,
			}
		}
		return DiffDecision{BookID: bookID, Winner: "cloud", ItemID: cloud.ItemID, Index: -1, ReadTimestamp: cTs}
	}
	if lTs > 0 && cTs == 0 {
		return DiffDecision{
			BookID: bookID, Winner: "local", ItemID: local.ItemID,
			Index: local.Index, ReadTimestamp: lTs, NeedUpload: true,
		}
	}
	return DiffDecision{BookID: bookID, Winner: "cloud", ItemID: cloud.ItemID, Index: -1, ReadTimestamp: cTs}
}

func (a *Account) readProgressMap(ctx context.Context) (map[string]Progress, error) {
	out := map[string]Progress{}
	raw, status, err := a.get(ctx, a.endpoint(progressPath))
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
		cand := Progress{
			BookID:        p.BookID,
			ItemID:        p.ItemID,
			ReadTimestamp: NormalizeTimestampSec(numToInt64(p.ReadTimestamp)),
		}
		if prev, ok := out[p.BookID]; !ok || shouldReplaceProgress(prev, cand) {
			out[p.BookID] = cand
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
		if list[i].ReadTimestamp != list[j].ReadTimestamp {
			return list[i].ReadTimestamp > list[j].ReadTimestamp
		}
		return list[i].BookID < list[j].BookID
	})
	return list, nil
}

// ReadHistory 返回按最近阅读时间排列的书籍与当前章节。
func (a *Account) ReadHistory(ctx context.Context) ([]ShelfBook, error) {
	books, _, err := a.ReadHistoryWithLocal(ctx, nil)
	return books, err
}

// ReadHistoryWithLocal 将云端阅读历史与本地历史记录进行 Diff 合并，选出每本书的最新进度并补全元数据。
func (a *Account) ReadHistoryWithLocal(ctx context.Context, locals []LocalRecord) ([]ShelfBook, []DiffDecision, error) {
	if err := a.requireLogin(); err != nil {
		return nil, nil, err
	}
	cloudMap, err := a.readProgressMap(ctx)
	if err != nil {
		return nil, nil, err
	}
	localMap := indexLocalRecords(locals)
	seen := make(map[string]struct{}, len(cloudMap)+len(localMap))
	for id := range cloudMap {
		seen[id] = struct{}{}
	}
	for id := range localMap {
		seen[id] = struct{}{}
	}

	books := make([]ShelfBook, 0, len(seen))
	decisions := make([]DiffDecision, 0, len(seen))
	for bookID := range seen {
		loc := localMap[bookID]
		d := DiffBookProgress(cloudMap[bookID], loc)
		if !validItemID(d.ItemID) {
			continue
		}
		decisions = append(decisions, d)
		sb := ShelfBook{
			BookID:        bookID,
			Title:         loc.Title,
			Author:        loc.Author,
			Cover:         loc.Cover,
			LastReadItem:  d.ItemID,
			ReadTimestamp: d.ReadTimestamp,
		}
		if d.Winner == "local" || d.Winner == "same" {
			sb.ChapterTitle = loc.ChapterTitle
		}
		books = append(books, sb)
	}

	sort.Slice(books, func(i, j int) bool {
		if books[i].ReadTimestamp != books[j].ReadTimestamp {
			return books[i].ReadTimestamp > books[j].ReadTimestamp
		}
		return books[i].BookID < books[j].BookID
	})
	sort.Slice(decisions, func(i, j int) bool {
		if decisions[i].ReadTimestamp != decisions[j].ReadTimestamp {
			return decisions[i].ReadTimestamp > decisions[j].ReadTimestamp
		}
		return decisions[i].BookID < decisions[j].BookID
	})

	if len(books) != 0 {
		a.fillChapterTitles(ctx, books)
	}
	a.fillMissingBookInfo(ctx, books)
	a.backfillNewerLocal(ctx, decisions)
	return books, decisions, nil
}

func (a *Account) fillMissingBookInfo(ctx context.Context, books []ShelfBook) {
	var missing []string
	for _, book := range books {
		if book.Title == "" {
			missing = append(missing, book.BookID)
		}
	}
	if len(missing) == 0 {
		return
	}
	info := a.bookSimpleInfo(ctx, missing)
	for i := range books {
		if s, ok := info[books[i].BookID]; ok && books[i].Title == "" {
			books[i].Title, books[i].Author, books[i].Cover = s.Title, s.Author, s.Cover
		}
	}
}

func indexLocalRecords(locals []LocalRecord) map[string]LocalRecord {
	out := make(map[string]LocalRecord, len(locals))
	for _, rec := range locals {
		if rec.BookID == "" {
			continue
		}
		rec.ReadTimestamp = NormalizeTimestampSec(rec.ReadTimestamp)
		if prev, ok := out[rec.BookID]; ok {
			if validItemID(prev.ItemID) && (!validItemID(rec.ItemID) || prev.ReadTimestamp >= rec.ReadTimestamp) {
				continue
			}
		}
		out[rec.BookID] = rec
	}
	return out
}

func (a *Account) backfillNewerLocal(ctx context.Context, decisions []DiffDecision) {
	uploaded := 0
	for _, d := range decisions {
		if !d.NeedUpload || !validItemID(d.ItemID) {
			continue
		}
		order := d.Index
		if order < 0 {
			order = 0
		}
		_ = a.UpdateProgressAt(ctx, d.BookID, d.ItemID, order, d.ReadTimestamp)
		uploaded++
		if uploaded >= maxBackfillUploads {
			break
		}
	}
}

// UpdateProgress 把阅读进度上报到番茄云端（使用当前时间）。
func (a *Account) UpdateProgress(ctx context.Context, bookID, itemID string, order int) error {
	return a.UpdateProgressAt(ctx, bookID, itemID, order, 0)
}

// UpdateProgressAt 把阅读进度按给定阅读时间戳（秒或毫秒，<=0 时取当前时间）上报到番茄云端。
func (a *Account) UpdateProgressAt(ctx context.Context, bookID, itemID string, order int, readTimestamp int64) error {
	if err := a.requireLogin(); err != nil {
		return err
	}
	if bookID == "" || itemID == "" {
		return fmt.Errorf("缺少 bookId 或 itemId")
	}
	ts := NormalizeTimestampSec(readTimestamp)
	now := time.Now().Unix()
	if ts <= 0 || ts > now+60 {
		ts = now
	}
	body := map[string]any{
		"book_id":        bookID,
		"item_id":        itemID,
		"read_progress":  order,
		"index":          order,
		"read_timestamp": ts,
		"genre_type":     0,
	}
	raw, status, err := a.postJSON(ctx, a.endpoint(updateProgPath), body)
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
