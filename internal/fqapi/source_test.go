package fqapi

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/local/fanqieweb/internal/fqapi/codec"
	"github.com/local/fanqieweb/internal/fqapi/pool"
	"github.com/local/fanqieweb/internal/fqapi/web"
	"github.com/local/fanqieweb/internal/resilience"
)

type handlerTransport struct{ h http.Handler }

func (t handlerTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	rec := httptest.NewRecorder()
	t.h.ServeHTTP(rec, req)
	return rec.Result(), nil
}

func mustLoadedStickyPool(t *testing.T, devices []pool.DeviceState, activate func(st *pool.DeviceState) string) *pool.DevicePool {
	t.Helper()
	slots := make([]*pool.PoolSlot, len(devices))
	for i := range devices {
		cp := devices[i]
		slots[i] = &pool.PoolSlot{Index: i, Device: &cp, Health: pool.SlotHealthy, RegisteredAt: time.Now().UnixMilli()}
	}
	raw, _ := json.Marshal(pool.PoolState{ActiveIndex: 0, Slots: slots})
	pFile := filepath.Join(t.TempDir(), "pool.json")
	if err := os.WriteFile(pFile, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	dp := pool.New(pool.Options{
		Path:     pFile,
		Size:     len(devices),
		Strategy: pool.StrategySticky,
		Activate: func(_ context.Context, st *pool.DeviceState) (string, error) { return activate(st), nil },
	})
	t.Cleanup(dp.Close)
	if err := dp.Load(); err != nil {
		t.Fatal(err)
	}
	return dp
}

func newTestNovelService(chapters map[string]string, statusOverride *atomic.Int32, hits *atomic.Int32) *NovelService {
	ns := NewNovelService("http://novel.test", 3*time.Second)
	ns.Client = &http.Client{
		Timeout: 3 * time.Second,
		Transport: handlerTransport{h: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if hits != nil {
				hits.Add(1)
			}
			switch {
			case r.URL.Path == "/api/fqnovel/chapter/batch":
				if statusOverride != nil && statusOverride.Load() >= 400 {
					http.Error(w, "sidecar error", int(statusOverride.Load()))
					return
				}
				var req struct {
					BookID     string   `json:"bookId"`
					ChapterIDs []string `json:"chapterIds"`
				}
				_ = json.NewDecoder(r.Body).Decode(&req)
				found := map[string]any{}
				for _, id := range req.ChapterIDs {
					if text, ok := chapters[id]; ok {
						found[id] = map[string]any{"chapterId": id, "bookId": req.BookID, "title": "第一章", "txtContent": text}
					}
				}
				if len(found) == 0 {
					_ = json.NewEncoder(w).Encode(map[string]any{"code": -1, "message": "获取章节失败（可能触发风控）"})
					return
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "message": "success", "data": map[string]any{"chapters": found}})
			case strings.HasPrefix(r.URL.Path, "/api/fqnovel/chapter/"):
				if statusOverride != nil && statusOverride.Load() >= 400 {
					http.Error(w, "sidecar error", int(statusOverride.Load()))
					return
				}
				parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/api/fqnovel/chapter/"), "/")
				id := parts[1]
				text, ok := chapters[id]
				if !ok {
					_ = json.NewEncoder(w).Encode(map[string]any{"code": -1, "message": "获取章节失败（可能触发风控）"})
					return
				}
				_ = json.NewEncoder(w).Encode(map[string]any{
					"code": 0, "message": "success",
					"data": map[string]any{"chapterId": id, "bookId": parts[0], "title": "第一章", "txtContent": text},
				})
			case r.URL.Path == "/api/fq-signature/health":
				_, _ = w.Write([]byte(`{"status":"UP"}`))
			case r.URL.Path == "/api/device":
				var dev SignerDevice
				_ = json.NewDecoder(r.Body).Decode(&dev)
				if dev.DeviceID == "" {
					http.Error(w, "deviceId required", http.StatusBadRequest)
					return
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
			default:
				http.NotFound(w, r)
			}
		})},
	}
	return ns
}

func TestNovelServiceFetchAndCircuitShortCircuit(t *testing.T) {
	var status, hits atomic.Int32
	status.Store(http.StatusBadGateway)

	now := time.Unix(1700000000, 0)
	ns := newTestNovelService(map[string]string{"c1": "正文一", "c2": "正文二"}, &status, &hits)
	ns.breaker = resilience.NewCircuitBreaker(resilience.BreakerConfig{
		Name: "novel-service", FailureThreshold: 1, Cooldown: 30 * time.Second,
		Now: func() time.Time { return now },
	})

	cs := NewChapterSource(nil, nil)
	cs.SetNovel(ns)

	_, _, err := cs.FetchBatch(context.Background(), "b1", []string{"c1", "c2", "c3"})
	if err == nil || hits.Load() != 1 || IsRateLimited(err) {
		t.Fatalf("502 应单次短路且不计入风控限流: hits=%d err=%v", hits.Load(), err)
	}

	status.Store(http.StatusOK)
	now = now.Add(30 * time.Second)
	text, source, err := cs.Fetch(context.Background(), "b1", "c1")
	if err != nil || source != SourceNovelService || text != "正文一" {
		t.Fatalf("恢复后应命中正文服务: text=%q source=%q err=%v", text, source, err)
	}
}

func TestBatchFullDecryptedUsesRotatedSessionKey(t *testing.T) {
	key1Hex := "00112233445566778899AABBCCDDEEFF"
	key2Hex := "FFEEDDCCBBAA99887766554433221100"
	key2Bytes, _ := hex.DecodeString(key2Hex)
	encWithKey2, _ := codec.AESCBCEncryptBase64([]byte("<p>换设备后的新密钥解密正文</p>"), key2Bytes, make([]byte, 16))

	client := New(Options{Timeout: 2})
	client.http.Transport = handlerTransport{h: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("device_id") == "0000000000001001" {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"item1": map[string]any{"content": encWithKey2}}})
	})}

	var seq atomic.Int32
	pSingle := pool.New(pool.Options{
		Path: filepath.Join(t.TempDir(), "single.json"), Size: 1, Strategy: pool.StrategySticky,
		Provision: func(_ context.Context) (*pool.PoolSlot, error) {
			n := seq.Add(1)
			return &pool.PoolSlot{
				Device:       &pool.DeviceState{DeviceID: fmt.Sprintf("%016d", 1000+int(n)), InstallID: fmt.Sprintf("%016d", 2000+int(n)), Model: "MI 12"},
				Health:       pool.SlotHealthy,
				RegisteredAt: time.Now().UnixMilli(),
			}, nil
		},
		Activate: func(_ context.Context, _ *pool.DeviceState) (string, error) { return key1Hex, nil },
	})
	t.Cleanup(pSingle.Close)
	ctx := context.Background()
	_ = pSingle.Ensure(ctx)
	client.UsePool(pSingle)

	var attempts int
	err := client.withDeviceSession(ctx, 3, func(_ *pool.Session) error {
		attempts++
		if attempts == 1 {
			return &APIError{Status: http.StatusForbidden, Msg: "forbidden"}
		}
		return nil
	})
	if err != nil || attempts != 2 {
		t.Fatalf("单槽首次 403 后重试应成功: attempts=%d err=%v", attempts, err)
	}

	pDual := mustLoadedStickyPool(t, []pool.DeviceState{
		{DeviceID: "0000000000001001", InstallID: "2001", Model: "MI 12"},
		{DeviceID: "0000000000001002", InstallID: "2002", Model: "MI 12"},
	}, func(st *pool.DeviceState) string {
		if st.DeviceID == "0000000000001001" {
			return key1Hex
		}
		return key2Hex
	})
	client.UsePool(pDual)

	got, err := client.BatchFullDecrypted(ctx, []string{"item1"}, "book1")
	if err != nil || !strings.Contains(got["item1"], "新密钥解密正文") {
		t.Fatalf("BatchFullDecrypted 切换后应解密成功: got=%v err=%v", got, err)
	}
}

func TestPureChannelRotatesOnIllegalAccessCode110AndSendsConsistentIdentity(t *testing.T) {
	keyHex := "FFEEDDCCBBAA99887766554433221100"
	keyBytes, _ := hex.DecodeString(keyHex)
	enc, _ := codec.AESCBCEncryptBase64([]byte("<p>纯算换设备后拿到的正文</p>"), keyBytes, make([]byte, 16))

	var lastQuery, lastCookie string
	client := New(Options{Timeout: 2})
	client.http.Transport = handlerTransport{h: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		lastQuery = r.URL.RawQuery
		lastCookie = r.Header.Get("Cookie")
		if r.URL.Query().Get("device_id") == "0000000000001001" {
			_, _ = w.Write([]byte(`{"code":110,"message":"ILLEGAL_ACCESS","data":{}}`))
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"item1": map[string]any{"content": enc}}})
	})}
	client.UsePool(mustLoadedStickyPool(t, []pool.DeviceState{
		{DeviceID: "0000000000001001", InstallID: "9001", Brand: "Xiaomi", Model: "MI 12", OSVersion: "12"},
		{DeviceID: "0000000000001002", InstallID: "9002", Brand: "Xiaomi", Model: "MI 12", OSVersion: "12"},
	}, func(_ *pool.DeviceState) string { return keyHex }))

	plain, err := client.FetchContentPure(context.Background(), "book1", "item1")
	if err != nil || !strings.Contains(plain, "纯算换设备后拿到的正文") {
		t.Fatalf("HTTP 200 code=110 ILLEGAL_ACCESS 时纯算应自动轮换设备成功: plain=%q err=%v", plain, err)
	}
	if !strings.Contains(lastQuery, "iid=9002") || !strings.Contains(lastQuery, "version_name=") || !strings.Contains(lastCookie, "install_id=9002") {
		t.Fatalf("纯算正文请求应携带真实设备 iid、version_name 与 Cookie: query=%s cookie=%s", lastQuery, lastCookie)
	}
}

func TestNovelServicePersistentRiskControlTripsBreakerAndFallsBackToPureBatch(t *testing.T) {
	keyHex := "00112233445566778899AABBCCDDEEFF"
	keyBytes, _ := hex.DecodeString(keyHex)
	enc1, _ := codec.AESCBCEncryptBase64([]byte("<p>本地纯算批量正文一</p>"), keyBytes, make([]byte, 16))
	enc2, _ := codec.AESCBCEncryptBase64([]byte("<p>本地纯算批量正文二</p>"), keyBytes, make([]byte, 16))

	var novelHits atomic.Int32
	ns := newTestNovelService(map[string]string{}, nil, &novelHits)

	client := New(Options{Timeout: 2})
	client.http.Transport = handlerTransport{h: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"code": 0, "data": map[string]any{"c1": map[string]any{"content": enc1}, "c2": map[string]any{"content": enc2}},
		})
	})}
	client.setDeviceAndKey(&Device{DeviceID: "0000000000001001", InstallID: "2001", Model: "MI 12"}, keyHex)

	cs := NewChapterSource(client, nil)
	cs.SetNovel(ns)

	got, src, err := cs.FetchBatch(context.Background(), "b1", []string{"c1", "c2", "c3"})
	if err != nil || len(got) != 2 || src == SourceNovelService {
		t.Fatalf("unidbg 风控失败时应短路回退本地纯算批量: got=%v src=%q err=%v", got, src, err)
	}
	if novelHits.Load() > 2 || ns.Available() {
		t.Fatalf("unidbg 命中风控应立即短路并进入短期熔断: hits=%d avail=%v", novelHits.Load(), ns.Available())
	}
}

func TestClassifyErrorMatrix(t *testing.T) {
	cases := []struct {
		err     error
		want    ErrorKind
		rotate  bool
		limited bool
	}{
		{&APIError{Status: http.StatusForbidden, Msg: "x"}, ErrKindDeviceBlocked, true, true},
		{&APIError{Status: http.StatusOK, Body: "", Msg: "网关返回空响应"}, ErrKindDeviceBlocked, true, true},
		{&APIError{Status: http.StatusOK, Code: 110, Body: `{"code":110}`, Msg: "ILLEGAL_ACCESS"}, ErrKindRateLimited, true, true},
		{&APIError{Status: http.StatusTooManyRequests, Msg: "too many"}, ErrKindRateLimited, true, true},
		{&APIError{Status: http.StatusBadGateway, Msg: "502"}, ErrKindUpstreamDown, false, false},
		{errors.New("正文服务不可达: dial tcp refused"), ErrKindUpstreamDown, false, false},
		{&APIError{Status: http.StatusOK, Body: `{"code":0}`}, ErrKindUnknown, false, false},
		{pool.ErrExhausted, ErrKindRateLimited, true, true},
	}
	for i, c := range cases {
		if ClassifyError(c.err) != c.want || ShouldRotateDevice(c.err) != c.rotate || IsRateLimited(c.err) != c.limited {
			t.Fatalf("case %d matrix mismatch: err=%v", i, c.err)
		}
	}
}

func TestActivatePremiumRequestShape(t *testing.T) {
	var gotQuery map[string]string
	var gotBody string

	c := New(Options{})
	c.http.Transport = handlerTransport{h: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotQuery = map[string]string{}
		for k := range r.URL.Query() {
			gotQuery[k] = r.URL.Query().Get(k)
		}
		b, _ := io.ReadAll(r.Body)
		gotBody = string(b)
		_, _ = w.Write([]byte(`{"code":0,"data":{"expire_time":"1767225600"}}`))
	})}

	old := privilegeAddURL
	privilegeAddURL = "http://priv.test/reading/user/privilege/add/v"
	defer func() { privilegeAddURL = old }()

	exp, err := c.ActivatePremium(context.Background(), &pool.DeviceState{
		DeviceID: "7400000000000000001", InstallID: "7400000000000000002", Model: "Pixel 4 XL",
	})
	if err != nil || exp != 1767225600 {
		t.Fatalf("ActivatePremium: exp=%d err=%v", exp, err)
	}
	if gotQuery["device_id"] != "7400000000000000001" || gotQuery["iid"] != "7400000000000000002" || !strings.Contains(gotBody, `"privilege_id":7210376203117531962`) {
		t.Fatalf("ActivatePremium 参数异常: query=%v body=%s", gotQuery, gotBody)
	}
}

func TestAppAndSDKSearchParsing(t *testing.T) {
	appRaw := []byte(`{"code":0,"search_tabs":[{"title":"书籍","tab_type":3,"data":[{"book_data":[{"book_id":"740123","book_name":"九二重工崛起，从隔壁小天仙开始","author":"测试作者","abstract":"简介文本","thumb_url":"https://img.example/1.jpg","pure_category_tags":"都市","word_number":"123456"}]}]}]}`)
	appRes, err := parseAppSearchTabs(appRaw)
	if err != nil || len(appRes) != 1 || appRes[0].BookID != "740123" || appRes[0].WordCount != 123456 {
		t.Fatalf("App 搜索解析异常: res=%+v err=%v", appRes, err)
	}

	sdkRaw := []byte("{\"code\":0,\"data\":{\"ret_data\":[{\"book_id\":\"740456\",\"title\":\"<em>九二</em>重工\x07<em>崛起</em> &amp; 1980\",\"author\":\"<em>作者B</em>\",\"abstract\":\"<em>摘要</em>内容\",\"category\":\"<em>都市</em>种田\"}]}}")
	sdkRes, err := parseFanqieSDKSearch(codec.StripControlChars(sdkRaw))
	if err != nil || len(sdkRes) != 1 || sdkRes[0].BookID != "740456" || sdkRes[0].Title != "九二重工崛起 & 1980" {
		t.Fatalf("SDK 搜索解析异常: res=%+v err=%v", sdkRes, err)
	}

	webRaw := []byte(`{"code":0,"data":{"search_book_data_list":[{"book_id":"740789","book_name":"<em>重工崛起</em>1990","author":"<em>作者C</em>","book_abstract":"<b>简介</b> &quot;测试&quot;","category":"<em>科幻</em>末世","last_chapter_title":"<em>第1章</em>"}]}}`)
	webRes, err := web.ParseSearch(webRaw)
	if err != nil || len(webRes) != 1 || webRes[0].Abstract != `简介 "测试"` {
		t.Fatalf("网页搜索解析异常: res=%+v err=%v", webRes, err)
	}
}

func TestFanqieSDKSearchUsesMainAppAIDAndFiltersNonText(t *testing.T) {
	var seenAIDs []string
	oldURL := fanqieSDKSearch
	defer func() { fanqieSDKSearch = oldURL }()
	fanqieSDKSearch = "http://sdk.test/api/novel/channel/homepage/search/search/v1/"

	client := New(Options{Timeout: 5})
	client.http = &http.Client{Transport: handlerTransport{h: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenAIDs = append(seenAIDs, r.URL.Query().Get("aid"))
		_, _ = w.Write([]byte(`{"code":0,"data":{"ret_data":[` +
			`{"book_id":"7685271683908783129","title":"重生92","author":"麻飞升仙","genre":"0"},` +
			`{"book_id":"7281195245084691518","title":"有声版","author":"番茄畅听","genre":"4"},` +
			`{"book_id":"7639692776371653657","title":"漫剧版","author":"圆桌动漫","genre":"905"},` +
			`{"book_id":"7301873838831176731","title":"活着","author":"余华","genre":"6"}` +
			`]}}`))
	})}}

	res, err := client.FanqieSDKSearch(context.Background(), "九二重工崛起")
	if err != nil || len(seenAIDs) != 1 || seenAIDs[0] != "1967" || len(res) != 2 {
		t.Fatalf("SDK 搜索过滤异常: seen=%v res=%+v err=%v", seenAIDs, res, err)
	}
}

func TestNovelServiceAutoRotatesDeviceOnRiskControl(t *testing.T) {
	var synced []SignerDevice
	var fetchCalls atomic.Int32

	ns := NewNovelService("http://novel.test", 5*time.Second)
	ns.Client = &http.Client{Transport: handlerTransport{h: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/device":
			var dev SignerDevice
			_ = json.NewDecoder(r.Body).Decode(&dev)
			synced = append(synced, dev)
			_, _ = w.Write([]byte(`{"code":0}`))
		case "/api/fqnovel/chapter/b1/c1":
			if fetchCalls.Add(1) == 1 {
				w.WriteHeader(http.StatusForbidden)
				_, _ = w.Write([]byte(`{"code":403,"message":"触发风控"}`))
				return
			}
			_, _ = w.Write([]byte(`{"code":0,"data":{"chapterId":"c1","bookId":"b1","title":"第1章","txtContent":"切设备后自动取回的正文","wordCount":12}}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})}}

	p2 := mustLoadedStickyPool(t, []pool.DeviceState{
		{DeviceID: "DEV_1", InstallID: "IID_1", Model: "MI 12"},
		{DeviceID: "DEV_2", InstallID: "IID_2", Model: "MI 12"},
	}, func(st *pool.DeviceState) string { return "KEY_" + st.DeviceID })

	res, err := ns.FetchChapterWithPool(context.Background(), p2, "b1", "c1")
	if err != nil || res == nil || res.Content != "切设备后自动取回的正文" {
		t.Fatalf("unidbg 命中 403 应自动切设备重试成功: res=%+v err=%v", res, err)
	}
	if len(synced) != 1 || synced[0].DeviceID != "DEV_2" || synced[0].ContentKey != "KEY_DEV_2" || fetchCalls.Load() != 2 {
		t.Fatalf("应推送 DEV_2 及其已激活密钥并重试成功: synced=%+v calls=%d", synced, fetchCalls.Load())
	}
}
