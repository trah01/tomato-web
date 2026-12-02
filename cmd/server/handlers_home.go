package main

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/local/fanqieweb/internal/fqapi/web"
)

func (s *server) searchHome(ctx context.Context, query string) ([]web.SearchResult, error) {
	data, err := s.api.Web().FetchHome(ctx)
	if err != nil {
		return nil, err
	}
	query = strings.ToLower(query)
	results := make([]web.SearchResult, 0)
	seen := make(map[string]bool)
	add := func(book web.SearchResult) {
		if book.BookID == "" || seen[book.BookID] {
			return
		}
		book.Title = s.decode(book.Title)
		book.Author = s.decode(book.Author)
		if !strings.Contains(strings.ToLower(book.Title), query) &&
			!strings.Contains(strings.ToLower(book.Author), query) {
			return
		}
		book.Abstract = s.decode(book.Abstract)
		results = append(results, book)
		seen[book.BookID] = true
	}
	for _, b := range data.Recommends {
		add(web.SearchResult{BookID: b.BookID, Title: b.BookName, Author: b.Author, Thumb: b.Thumb, Abstract: b.Abstract, Category: b.Category})
	}
	for _, b := range data.RankTop {
		add(web.SearchResult{BookID: b.BookID, Title: b.BookName, Author: b.Author, Thumb: b.Thumb, Abstract: b.Abstract, Category: b.Category})
	}
	for _, b := range data.Recents {
		add(web.SearchResult{BookID: b.BookID, Title: b.BookName, Author: b.Author, Category: b.Category})
	}
	return results, nil
}

func (s *server) handleHome(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
	defer cancel()

	data, err := s.api.Web().FetchHome(ctx)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{
			"error":  "首页数据获取失败",
			"detail": err.Error(),
		})
		return
	}

	s.decodeRank(data.RankTop)
	for i := range data.Recommends {
		data.Recommends[i].BookName = s.decode(data.Recommends[i].BookName)
		data.Recommends[i].Author = s.decode(data.Recommends[i].Author)
		data.Recommends[i].Abstract = web.TrimAbstract(s.decode(data.Recommends[i].Abstract), 110)
	}
	for i := range data.RankTop {
		data.RankTop[i].Abstract = web.TrimAbstract(data.RankTop[i].Abstract, 90)
	}
	for i := range data.Recents {
		data.Recents[i].BookName = s.decode(data.Recents[i].BookName)
		data.Recents[i].Chapter = s.decode(data.Recents[i].Chapter)
		data.Recents[i].Author = s.decode(data.Recents[i].Author)
	}
	writeJSON(w, http.StatusOK, data)
}

func (s *server) handlePeakRank(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()

	books, err := s.api.Web().FetchPeakRank(ctx)
	if err != nil {
		s.logger.Printf("巅峰榜获取失败: %v", err)
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": "巅峰榜暂时无法加载"})
		return
	}
	for i := range books {
		books[i].BookName = s.decode(books[i].BookName)
		books[i].Category = s.decode(books[i].Category)
	}
	writeJSON(w, http.StatusOK, map[string]any{"books": books})
}

func (s *server) handleRank(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/api/rank/categories" {
		writeJSON(w, http.StatusOK, map[string]any{
			"male":   web.RankCategories[1],
			"female": web.RankCategories[2],
		})
		return
	}

	q := r.URL.Query()
	gender := atoiDefault(q.Get("gender"), 1)
	catID := atoiDefault(q.Get("categoryId"), 1141)
	mold := atoiDefault(q.Get("mold"), 2)
	offset := atoiDefault(q.Get("offset"), 0)
	limit := min(atoiDefault(q.Get("limit"), 20), 50)

	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()

	books, total, err := s.api.Web().FetchRank(ctx, gender, catID, mold, offset, limit)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{
			"error":  "榜单获取失败",
			"detail": err.Error(),
		})
		return
	}
	s.decodeRank(books)
	for i := range books {
		books[i].Abstract = web.TrimAbstract(books[i].Abstract, 100)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"gender":     gender,
		"categoryId": catID,
		"category":   web.CategoryName(gender, catID),
		"mold":       mold,
		"moldName":   map[int]string{1: "新书榜", 2: "阅读榜"}[mold],
		"offset":     offset,
		"limit":      limit,
		"total":      total,
		"books":      books,
	})
}

func (s *server) handleRecent(w http.ResponseWriter, r *http.Request) {
	limit := atoiDefault(r.URL.Query().Get("limit"), 20)
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()

	list, err := s.api.Web().FetchRecentUpdate(ctx, limit)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{
			"error": "更新列表获取失败", "detail": err.Error(),
		})
		return
	}
	for i := range list {
		list[i].BookName = s.decode(list[i].BookName)
		list[i].Chapter = s.decode(list[i].Chapter)
		list[i].Author = s.decode(list[i].Author)
	}
	writeJSON(w, http.StatusOK, map[string]any{"list": list, "count": len(list)})
}

func (s *server) decode(v string) string {
	if s.dec == nil || v == "" {
		return v
	}
	return s.dec.Decode(v)
}

func (s *server) decodeRank(books []web.RankBook) {
	for i := range books {
		books[i].BookName = s.decode(books[i].BookName)
		books[i].Author = s.decode(books[i].Author)
		books[i].Abstract = s.decode(books[i].Abstract)
		books[i].LastChapter = s.decode(books[i].LastChapter)
	}
}

func atoiDefault(s string, def int) int {
	if s == "" {
		return def
	}
	v, err := strconv.Atoi(s)
	if err != nil {
		return def
	}
	return v
}
