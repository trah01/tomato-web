package web

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strconv"
)

// Category 是榜单分类。
type Category struct {
	ID     int    `json:"id"`
	Name   string `json:"name"`
	Gender int    `json:"gender"` // 1=男频 2=女频
}

// RankCategories 男频与女频的榜单分类。
var RankCategories = map[int][]Category{
	1: {
		{1141, "西方奇幻", 1}, {1140, "东方仙侠", 1}, {8, "科幻末世", 1},
		{261, "都市日常", 1}, {124, "都市修真", 1}, {1014, "都市高武", 1},
		{273, "历史古代", 1}, {27, "战神赘婿", 1}, {263, "都市种田", 1},
		{258, "传统玄幻", 1}, {272, "历史脑洞", 1}, {539, "悬疑脑洞", 1},
		{262, "都市脑洞", 1}, {257, "玄幻脑洞", 1}, {751, "悬疑灵异", 1},
		{504, "抗战谍战", 1}, {746, "游戏体育", 1}, {718, "动漫衍生", 1},
		{1016, "男频衍生", 1},
	},
	2: {
		{1139, "古风世情", 2}, {8, "科幻末世", 2}, {746, "游戏体育", 2},
		{1015, "女频衍生", 2}, {248, "玄幻言情", 2}, {23, "种田", 2},
		{79, "年代", 2}, {267, "现言脑洞", 2}, {246, "宫斗宅斗", 2},
		{539, "悬疑脑洞", 2}, {253, "古言脑洞", 2}, {24, "快穿", 2},
		{749, "青春甜宠", 2}, {745, "星光璀璨", 2}, {747, "女频悬疑", 2},
		{750, "职场婚恋", 2}, {748, "豪门总裁", 2}, {1017, "民国言情", 2},
	},
}

// RankBook 是榜单里的一本书。
type RankBook struct {
	BookID         string `json:"bookId"`
	BookName       string `json:"bookName"`
	Author         string `json:"author"`
	Abstract       string `json:"abstract"`
	Category       string `json:"category"`
	Thumb          string `json:"thumb"`
	ReadCount      int64  `json:"readCount"`
	WordNumber     int64  `json:"wordNumber"`
	CurrentPos     int    `json:"pos"`
	RankPosDiff    int    `json:"posDiff"`
	LastChapter    string `json:"lastChapter"`
	CreationStatus int    `json:"status"`
	FirstChapter   string `json:"firstChapterItemId"`
}

// PeakBook 是番茄巅峰榜里的一本书。
type PeakBook struct {
	BookID   string `json:"bookId"`
	BookName string `json:"bookName"`
	Category string `json:"category"`
	Thumb    string `json:"thumb"`
}

// FetchPeakRank 获取番茄官网首页的巅峰榜。
func (c *Client) FetchPeakRank(ctx context.Context) ([]PeakBook, error) {
	q := url.Values{"limit": {"200"}, "offset": {"0"}}
	var payload struct {
		BookList []struct {
			BookID   string `json:"book_id"`
			BookName string `json:"book_name"`
			Category string `json:"category"`
			ThumbURL string `json:"thumb_url"`
		} `json:"book_list"`
	}
	if err := webGetJSON(c, ctx, "/api/author/misc/top_book_list/v1/", q, true, &payload); err != nil {
		return nil, err
	}
	books := make([]PeakBook, 0, len(payload.BookList))
	for _, book := range payload.BookList {
		if book.BookID != "" && book.BookName != "" {
			books = append(books, PeakBook{BookID: book.BookID, BookName: book.BookName, Category: book.Category, Thumb: book.ThumbURL})
		}
	}
	return books, nil
}

// FetchRank 拉取某个榜单分类，rankMold 1=新书榜 2=阅读榜。
func (c *Client) FetchRank(ctx context.Context, gender, categoryID, rankMold, offset, limit int) ([]RankBook, int, error) {
	q := url.Values{}
	q.Set("app_id", "2503")
	q.Set("rank_list_type", "3")
	q.Set("offset", strconv.Itoa(offset))
	q.Set("limit", strconv.Itoa(limit))
	q.Set("category_id", strconv.Itoa(categoryID))
	q.Set("rank_version", "")
	q.Set("gender", strconv.Itoa(gender))
	q.Set("rankMold", strconv.Itoa(rankMold))

	var jr struct {
		Data struct {
			TotalNum json.Number `json:"total_num"`
			BookList []struct {
				BookID           string      `json:"bookId"`
				BookName         string      `json:"bookName"`
				Author           string      `json:"author"`
				Abstract         string      `json:"abstract"`
				Category         string      `json:"category"`
				ThumbURI         string      `json:"thumbUri"`
				ReadCount        json.Number `json:"readCount"`
				ReadCountAlt     json.Number `json:"read_count"`
				WordNumber       json.Number `json:"wordNumber"`
				CurrentPos       int         `json:"currentPos"`
				RankPosDiff      int         `json:"rankPosDiff"`
				LastChapterTitle string      `json:"lastChapterTitle"`
				CreationStatus   json.Number `json:"creationStatus"`
				FirstChapter     string      `json:"firstChapterItemId"`
			} `json:"book_list"`
		} `json:"data"`
	}
	cache := offset == 0 && limit == 12 && rankMold == 2 && hasRankCategory(gender, categoryID)
	if err := webGetJSON(c, ctx, "/api/rank/category/list", q, cache, &jr); err != nil {
		return nil, 0, err
	}

	out := make([]RankBook, 0, len(jr.Data.BookList))
	for _, b := range jr.Data.BookList {
		rc := numToInt64(b.ReadCount)
		if rc == 0 {
			rc = numToInt64(b.ReadCountAlt)
		}
		out = append(out, RankBook{
			BookID: b.BookID, BookName: b.BookName, Author: b.Author,
			Abstract: b.Abstract, Category: b.Category, Thumb: b.ThumbURI,
			ReadCount: rc, WordNumber: numToInt64(b.WordNumber),
			CurrentPos: b.CurrentPos, RankPosDiff: b.RankPosDiff,
			LastChapter: b.LastChapterTitle, CreationStatus: int(numToInt64(b.CreationStatus)),
			FirstChapter: b.FirstChapter,
		})
	}
	return out, int(numToInt64(jr.Data.TotalNum)), nil
}

func hasRankCategory(gender, id int) bool {
	for _, cat := range RankCategories[gender] {
		if cat.ID == id {
			return true
		}
	}
	return false
}

// CategoryName 查找分类名。
func CategoryName(gender, id int) string {
	for _, cat := range RankCategories[gender] {
		if cat.ID == id {
			return cat.Name
		}
	}
	return fmt.Sprintf("分类%d", id)
}
