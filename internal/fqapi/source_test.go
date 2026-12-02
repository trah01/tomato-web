package fqapi

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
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

func newTestNovelService(chapters map[string]string, statusOverride *atomic.Int32, hits *atomic.Int32) *NovelService {
	ns := NewNovelService("http://novel.test", 3*time.Second)
	ns.Client = &http.Client{
		Timeout: 3 * time.Second,
		Transport: handlerTransport{h: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if hits != nil {
				hits.Add(1)
			}
			switch {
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
					"code":    0,
					"message": "success",
					"data": map[string]any{
						"chapterId":  id,
						"bookId":     parts[0],
						"title":      "第一章",
						"txtContent": text,
					},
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
	var status atomic.Int32
	var hits atomic.Int32
	status.Store(http.StatusBadGateway)

	now := time.Unix(1700000000, 0)
	ns := newTestNovelService(map[string]string{"c1": "正文一", "c2": "正文二"}, &status, &hits)
	ns.breaker = resilience.NewCircuitBreaker(resilience.BreakerConfig{
		Name:             "novel-service",
		FailureThreshold: 1,
		Cooldown:         30 * time.Second,
		Now:              func() time.Time { return now },
	})

	cs := NewChapterSource(nil, nil)
	cs.SetNovel(ns)

	// 批量请求 3 章，首章 502 后立即熔断并短路剩余章节，总共只请求 1 次而非 3 次。
	_, _, err := cs.FetchBatch(context.Background(), "b1", []string{"c1", "c2", "c3"})
	if err == nil {
		t.Fatal("远程签名服务 502 且无本地保底时应报错")
	}
	if hits.Load() != 1 {
		t.Fatalf("远程签名服务 502 应短路剩余章节，实际请求 %d 次，期望 1", hits.Load())
	}
	if IsRateLimited(err) {
		t.Fatalf("远程签名服务 502 不应误判为番茄风控限流: %v", err)
	}

	// 冷却后服务恢复，半开探测成功自动切回。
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
	encWithKey2, err := codec.AESCBCEncryptBase64([]byte("<p>换设备后的新密钥解密正文</p>"), key2Bytes, make([]byte, 16))
	if err != nil {
		t.Fatalf("encrypt: %v", err)
	}

	client := New(Options{Timeout: 2})
	client.http.Transport = handlerTransport{h: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// 设备 1001 命中 403，切换到设备 1002 后返回用 key2 加密的密文。
		if r.URL.Query().Get("device_id") == "0000000000001001" {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"code": 0,
			"data": map[string]any{
				"item1": map[string]any{"content": encWithKey2},
			},
		})
	})}

	var seq atomic.Int32
	p := pool.New(pool.Options{
		Path:     filepath.Join(t.TempDir(), "pool.json"),
		Size:     2,
		Strategy: pool.StrategySticky,
		Provision: func(ctx context.Context) (*pool.PoolSlot, error) {
			n := seq.Add(1)
			return &pool.PoolSlot{
				Device: &pool.DeviceState{
					DeviceID:  fmt.Sprintf("%016d", 1000+int(n)),
					InstallID: fmt.Sprintf("%016d", 2000+int(n)),
					Model:     "Pixel 4 XL",
				},
				Health:       pool.SlotHealthy,
				RegisteredAt: time.Now().UnixMilli(),
			}, nil
		},
		Activate: func(ctx context.Context, st *pool.DeviceState) (string, error) {
			if st.DeviceID == "0000000000001001" {
				return key1Hex, nil
			}
			return key2Hex, nil
		},
	})
	ctx := context.Background()
	if err := p.Ensure(ctx); err != nil {
		t.Fatalf("Ensure: %v", err)
	}
	// 1) 单槽首次 403 不会直接放弃，而是自动退避重试一次。
	client.UsePool(p)
	var attempts int
	err = client.withDeviceSession(ctx, 3, func(sess *pool.Session) error {
		attempts++
		if attempts == 1 {
			return &APIError{Status: http.StatusForbidden, Msg: "forbidden"}
		}
		return nil
	})
	if err != nil || attempts != 2 {
		t.Fatalf("首次 403 后重试应成功: attempts=%d err=%v", attempts, err)
	}

	// 2) 验证 BatchFullDecrypted 在换设备后用新设备的 key2 解密成功（修复旧版旧密钥错配 bug）。
	rawPool, _ := json.Marshal(pool.PoolState{
		ActiveIndex: 0,
		Slots: []*pool.PoolSlot{
			{Index: 0, Device: &pool.DeviceState{DeviceID: "0000000000001001", InstallID: "1"}, Health: pool.SlotHealthy},
			{Index: 1, Device: &pool.DeviceState{DeviceID: "0000000000001002", InstallID: "2"}, Health: pool.SlotHealthy},
		},
	})
	pDualFile := filepath.Join(t.TempDir(), "dual.json")
	if err := os.WriteFile(pDualFile, rawPool, 0o600); err != nil {
		t.Fatal(err)
	}
	pDual := pool.New(pool.Options{
		Path:     pDualFile,
		Size:     2,
		Strategy: pool.StrategySticky,
		Activate: func(ctx context.Context, st *pool.DeviceState) (string, error) {
			if st.DeviceID == "0000000000001001" {
				return key1Hex, nil
			}
			return key2Hex, nil
		},
	})
	if err := pDual.Load(); err != nil {
		t.Fatal(err)
	}
	client.UsePool(pDual)

	got, err := client.BatchFullDecrypted(ctx, []string{"item1"}, "book1")
	if err != nil {
		t.Fatalf("BatchFullDecrypted 切换后应解密成功: %v", err)
	}
	if !strings.Contains(got["item1"], "新密钥解密正文") {
		t.Fatalf("解密正文不对: %q", got["item1"])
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
		{&APIError{Status: http.StatusTooManyRequests, Msg: "too many"}, ErrKindRateLimited, true, true},
		{&APIError{Status: http.StatusBadGateway, Msg: "502"}, ErrKindUpstreamDown, false, false},
		{errors.New("正文服务不可达: dial tcp refused"), ErrKindUpstreamDown, false, false},
		{&APIError{Status: http.StatusOK, Body: `{"code":0}`}, ErrKindUnknown, false, false},
		{pool.ErrExhausted, ErrKindRateLimited, true, true},
	}
	for i, c := range cases {
		if got := ClassifyError(c.err); got != c.want {
			t.Fatalf("case %d: ClassifyError = %v, want %v", i, got, c.want)
		}
		if got := ShouldRotateDevice(c.err); got != c.rotate {
			t.Fatalf("case %d: ShouldRotateDevice = %v, want %v", i, got, c.rotate)
		}
		if got := IsRateLimited(c.err); got != c.limited {
			t.Fatalf("case %d: IsRateLimited = %v, want %v", i, got, c.limited)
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
		DeviceID:  "7400000000000000001",
		InstallID: "7400000000000000002",
		Model:     "Pixel 4 XL",
	})
	if err != nil {
		t.Fatalf("ActivatePremium: %v", err)
	}
	if exp != 1767225600 {
		t.Fatalf("expire = %d", exp)
	}
	if gotQuery["device_id"] != "7400000000000000001" || gotQuery["iid"] != "7400000000000000002" {
		t.Fatalf("query 设备参数不对: %v", gotQuery)
	}
	if !strings.Contains(gotBody, `"privilege_id":7210376203117531962`) {
		t.Fatalf("body 缺少 privilege_id: %s", gotBody)
	}
}

func TestDecryptChapterAutoGunzip(t *testing.T) {
	keyHex := "00112233445566778899AABBCCDDEEFF"
	key, _ := hex.DecodeString(keyHex)
	gz, err := codec.GzipBytes([]byte("<p>压缩后的章节正文内容</p>"))
	if err != nil {
		t.Fatalf("GzipBytes: %v", err)
	}
	enc, err := codec.AESCBCEncryptBase64(gz, key, make([]byte, 16))
	if err != nil {
		t.Fatalf("encrypt: %v", err)
	}
	plain, err := DecryptChapter(enc, keyHex)
	if err != nil {
		t.Fatalf("DecryptChapter: %v", err)
	}
	if plain != "<p>压缩后的章节正文内容</p>" {
		t.Fatalf("解压后正文不对: %q", plain)
	}
}

func TestTTEncryptAndCMHandshake(t *testing.T) {
	out, err := codec.TTEncrypt([]byte(`{"magic_tag":"ss_app_log"}`))
	if err != nil {
		t.Fatalf("TTEncrypt: %v", err)
	}
	if !bytes.HasPrefix(out, codec.TTMagic) || len(out) <= len(codec.TTMagic)+32 {
		t.Fatalf("TTEncrypt 输出格式异常: len=%d", len(out))
	}

	cm, err := codec.NewCMHandshake()
	if err != nil {
		t.Fatalf("NewCMHandshake: %v", err)
	}
	p := codec.CMPrime()
	serverPriv := big.NewInt(1234567890123456789)
	serverPub := new(big.Int).Exp(big.NewInt(2), serverPriv, p)
	clientPub := new(big.Int).SetBytes(cm.Pub)
	shared := new(big.Int).Exp(clientPub, serverPriv, p).Bytes()

	gzPlain, _ := codec.GzipBytes([]byte("DH 握手解密的正文内容"))
	enc, err := codec.AESCBCEncryptBase64(gzPlain, shared[:32], make([]byte, 16))
	if err != nil {
		t.Fatalf("encrypt with DH shared key: %v", err)
	}
	got, err := cm.Decrypt(base64.StdEncoding.EncodeToString(serverPub.Bytes()), enc)
	if err != nil || got != "DH 握手解密的正文内容" {
		t.Fatalf("CM DH 解密失败: got=%q err=%v", got, err)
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
	if err != nil || len(sdkRes) != 1 || sdkRes[0].BookID != "740456" ||
		sdkRes[0].Title != "九二重工崛起 & 1980" ||
		sdkRes[0].Author != "作者B" ||
		sdkRes[0].Abstract != "摘要内容" ||
		sdkRes[0].Category != "都市种田" {
		t.Fatalf("SDK 搜索解析异常: res=%+v err=%v", sdkRes, err)
	}

	webRaw := []byte(`{"code":0,"data":{"search_book_data_list":[{"book_id":"740789","book_name":"<em>重工崛起</em>1990","author":"<em>作者C</em>","book_abstract":"<b>简介</b> &quot;测试&quot;","category":"<em>科幻</em>末世","last_chapter_title":"<em>第1章</em>"}]}}`)
	webRes, err := web.ParseSearch(webRaw)
	if err != nil || len(webRes) != 1 ||
		webRes[0].Title != "重工崛起1990" ||
		webRes[0].Author != "作者C" ||
		webRes[0].Abstract != `简介 "测试"` ||
		webRes[0].Category != "科幻末世" ||
		webRes[0].LastTitle != "第1章" {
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
			`{"book_id":"7685271683908783129","title":"重生92：隔壁天仙成了小尾巴","author":"麻飞升仙","genre":"0","category":"都市脑洞"},` +
			`{"book_id":"7281195245084691518","title":"有声版","author":"番茄畅听","genre":"4","category":"悬疑脑洞"},` +
			`{"book_id":"7639692776371653657","title":"漫剧版","author":"圆桌动漫","genre":"905"},` +
			`{"book_id":"7432317873114057790","title":"#话题","author":"路人","genre":"3"},` +
			`{"book_id":"7301873838831176731","title":"活着","author":"余华","genre":"6","category":"文学经典"}` +
			`]}}`))
	})}}

	res, err := client.FanqieSDKSearch(context.Background(), "九二重工崛起，从隔壁小天仙开始")
	if err != nil {
		t.Fatalf("FanqieSDKSearch: %v", err)
	}
	if len(seenAIDs) != 1 || seenAIDs[0] != "1967" {
		t.Fatalf("应优先使用番茄主站 aid=1967，实际=%v", seenAIDs)
	}
	if len(res) != 2 || res[0].BookID != "7685271683908783129" || res[1].BookID != "7301873838831176731" {
		t.Fatalf("应保留网文(genre=0)与出版书(genre=6)并过滤听书/漫剧/话题，实际=%+v", res)
	}
}

func TestNovelServiceAutoRotatesDeviceOnRiskControl(t *testing.T) {
	var syncedIDs []string
	var fetchCalls atomic.Int32

	ns := NewNovelService("http://novel.test", 5*time.Second)
	ns.Client = &http.Client{Transport: handlerTransport{h: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/device":
			var dev SignerDevice
			_ = json.NewDecoder(r.Body).Decode(&dev)
			syncedIDs = append(syncedIDs, dev.DeviceID)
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

	state := pool.PoolState{
		Slots: []*pool.PoolSlot{
			{Index: 0, Device: &pool.DeviceState{DeviceID: "DEV_1", InstallID: "IID_1", Model: "MI 12"}, Health: pool.SlotHealthy, RegisteredAt: time.Now().UnixMilli()},
			{Index: 1, Device: &pool.DeviceState{DeviceID: "DEV_2", InstallID: "IID_2", Model: "MI 12"}, Health: pool.SlotHealthy, RegisteredAt: time.Now().UnixMilli()},
		},
		ActiveIndex: 0,
	}
	raw, _ := json.Marshal(state)
	poolPath := filepath.Join(t.TempDir(), "pool2.json")
	if err := os.WriteFile(poolPath, raw, 0o600); err != nil {
		t.Fatalf("write pool2: %v", err)
	}
	p2 := pool.New(pool.Options{
		Path:     poolPath,
		Size:     2,
		Strategy: pool.StrategySticky,
		Activate: func(ctx context.Context, st *pool.DeviceState) (string, error) { return "KEY_" + st.DeviceID, nil },
	})
	defer p2.Close()
	if err := p2.Load(); err != nil {
		t.Fatalf("Load pool2: %v", err)
	}

	res, err := ns.FetchChapterWithPool(context.Background(), p2, "b1", "c1")
	if err != nil || res == nil || res.Content != "切设备后自动取回的正文" {
		t.Fatalf("unidbg 命中 403 应自动切设备重试成功: res=%+v err=%v", res, err)
	}
	if len(syncedIDs) != 1 || syncedIDs[0] != "DEV_2" {
		t.Fatalf("应自动推送 DEV_2 到 /api/device, 实际=%v", syncedIDs)
	}
	if fetchCalls.Load() != 2 {
		t.Fatalf("应共请求 2 次（首败+换设备重试成功），实际=%d", fetchCalls.Load())
	}
}
