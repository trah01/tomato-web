package account

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func writeTestAccountFile(t *testing.T, dir string, sv savedSession) string {
	t.Helper()
	p := filepath.Join(dir, "account.json")
	raw, err := json.Marshal(sv)
	if err != nil {
		t.Fatalf("marshal savedSession: %v", err)
	}
	if err := os.WriteFile(p, raw, 0o600); err != nil {
		t.Fatalf("write account.json: %v", err)
	}
	return p
}

func TestRestoreSavedPopulatesUserAndCookieImmediately(t *testing.T) {
	storePath := writeTestAccountFile(t, t.TempDir(), savedSession{
		User:   &UserInfo{ID: "10086", Name: "测试读者", IsVip: true},
		Domain: "fanqienovel.com",
		Cookie: "sessionid=abc123; passport_csrf_token=xyz",
	})

	acct := New(storePath)
	acct.client.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		t.Fatalf("RestoreSaved should not trigger network request: %s", r.URL.String())
		return nil, nil
	})

	u := acct.RestoreSaved()
	if u == nil || u.Name != "测试读者" || u.ID != "10086" {
		t.Fatalf("RestoreSaved() = %+v, want 测试读者(10086)", u)
	}
	if !acct.LoggedIn() {
		t.Fatal("expected LoggedIn() == true right after RestoreSaved()")
	}
	if !strings.Contains(acct.Cookie(), "sessionid=abc123") {
		t.Fatalf("expected restored cookie in jar, got %q", acct.Cookie())
	}
}

func TestLoadPreservesRestoredSessionOnTransientNetworkError(t *testing.T) {
	storePath := writeTestAccountFile(t, t.TempDir(), savedSession{
		User:   &UserInfo{ID: "10086", Name: "离线读者"},
		Domain: "fanqienovel.com",
		Cookie: "sessionid=offline123",
	})

	acct := New(storePath)
	acct.client.Transport = roundTripFunc(func(*http.Request) (*http.Response, error) {
		return nil, errors.New("dial tcp: lookup fanqienovel.com: i/o timeout")
	})

	acct.RestoreSaved()
	u := acct.Load(context.Background())
	if u == nil || u.Name != "离线读者" || !acct.LoggedIn() {
		t.Fatalf("Load() on transient network error wiped restored session: u=%+v loggedIn=%v", u, acct.LoggedIn())
	}
}

func TestLoadClearsSessionWhenUpstreamReportsLoggedOut(t *testing.T) {
	storePath := writeTestAccountFile(t, t.TempDir(), savedSession{
		User:   &UserInfo{ID: "10086", Name: "过期读者"},
		Domain: "fanqienovel.com",
		Cookie: "sessionid=expired123",
	})

	acct := New(storePath)
	acct.client.Transport = roundTripFunc(func(*http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     make(http.Header),
			Body:       io.NopCloser(strings.NewReader(`{"code":0,"data":{"id":0,"name":""}}`)),
		}, nil
	})

	acct.RestoreSaved()
	u := acct.Load(context.Background())
	if u != nil || acct.LoggedIn() {
		t.Fatalf("expected expired cookie to clear session, got u=%+v loggedIn=%v", u, acct.LoggedIn())
	}
	if _, err := os.Stat(storePath); !os.IsNotExist(err) {
		t.Fatalf("expected expired account.json to be removed, stat err=%v", err)
	}
}

func TestLoginWithCookieStripsHeaderPrefixAndPersists(t *testing.T) {
	storePath := filepath.Join(t.TempDir(), "account.json")
	acct := New(storePath)
	acct.client.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		ck := r.Header.Get("Cookie")
		if !strings.Contains(ck, "sessionid=360browser") {
			t.Fatalf("expected cleaned sessionid cookie, got %q", ck)
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     make(http.Header),
			Body:       io.NopCloser(strings.NewReader(`{"code":0,"data":{"id":"2048","name":"360用户","isVip":false}}`)),
		}, nil
	})

	u, err := acct.LoginWithCookie(context.Background(), "Cookie: sessionid=360browser; uid_tt=99\r\n")
	if err != nil || u == nil || u.Name != "360用户" {
		t.Fatalf("LoginWithCookie err=%v user=%+v", err, u)
	}

	reopened := New(storePath)
	restored := reopened.RestoreSaved()
	if restored == nil || restored.Name != "360用户" || !reopened.LoggedIn() {
		t.Fatalf("reopened RestoreSaved() = %+v, loggedIn=%v", restored, reopened.LoggedIn())
	}
}
