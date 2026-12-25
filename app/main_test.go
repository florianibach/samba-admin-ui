package main

import (
	"errors"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAdminAuthAndStatic(t *testing.T) {
	file := filepath.Join(t.TempDir(), "password")
	if _, err := adminAuth("admin", file); err == nil {
		t.Fatal("missing password file must fail closed")
	}
	const password = "fixture-not-a-real-password"
	if err := os.WriteFile(file, []byte(password+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	auth, err := adminAuth("admin", file)
	if err != nil {
		t.Fatal(err)
	}
	assets, err := fs.Sub(staticFS, "static")
	if err != nil {
		t.Fatal(err)
	}
	h := auth((&App{}).routes(assets))
	for _, tc := range []struct {
		name, password string
		want           int
	}{
		{"anonymous", "", 401}, {"wrong", "wrong", 401}, {"authenticated", password, 200},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest("GET", "/static/app.css", nil)
			if tc.password != "" {
				r.SetBasicAuth("admin", tc.password)
			}
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			if w.Code != tc.want {
				t.Fatalf("got %d, want %d", w.Code, tc.want)
			}
		})
	}
	csrf := auth(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(204) }))
	for _, origin := range []string{"https://admin.example", "https://unrelated.example"} {
		r := httptest.NewRequest("POST", "https://admin.example/reload", nil)
		r.SetBasicAuth("admin", password)
		r.Header.Set("Origin", origin)
		w := httptest.NewRecorder()
		csrf.ServeHTTP(w, r)
		if (origin == "https://admin.example" && w.Code != 204) || (origin != "https://admin.example" && w.Code != 403) {
			t.Fatalf("origin %s returned %d", origin, w.Code)
		}
	}
}

func TestOptionalAuthStillChecksOrigin(t *testing.T) {
	protect, err := adminAuth("admin", "")
	if err != nil {
		t.Fatal(err)
	}
	h := protect(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(204) }))
	for _, tc := range []struct {
		method, origin string
		want           int
	}{
		{"GET", "", 204}, {"POST", "https://admin.example", 204}, {"POST", "https://unrelated.example", 403},
	} {
		r := httptest.NewRequest(tc.method, "https://admin.example/reload", nil)
		if tc.origin != "" {
			r.Header.Set("Origin", tc.origin)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != tc.want {
			t.Fatalf("got %d, want %d", w.Code, tc.want)
		}
	}
}

func TestUncheckedBrowseable(t *testing.T) {
	dir := t.TempDir()
	conf := filepath.Join(dir, "smb.conf")
	index := filepath.Join(dir, "shares.conf")
	for f, data := range map[string]string{
		conf:                             "[global]\ninclude = " + index + "\n",
		filepath.Join(dir, "testparm"):   "#!/bin/sh\nprintf '[global]\\n'\n",
		filepath.Join(dir, "smbcontrol"): "#!/bin/sh\nexit 0\n",
	} {
		if err := os.WriteFile(f, []byte(data), 0700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	t.Setenv("UI_SHARES_DIR", dir)
	t.Setenv("UI_SHARES_INDEX", index)
	form := url.Values{"name": {"demo"}, "path": {dir}}
	r := httptest.NewRequest("POST", "/shares/create", strings.NewReader(form.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w := httptest.NewRecorder()
	(&App{smbConf: conf}).shareCreate(w, r)
	b, err := os.ReadFile(filepath.Join(dir, "demo.conf"))
	if w.Code != 303 || err != nil || !strings.Contains(string(b), "browseable = no") {
		t.Fatalf("status %d, config %q, err %v", w.Code, b, err)
	}
}

func TestPersistAfterRollsBack(t *testing.T) {
	failure := errors.New("test failure")
	var calls string
	err := persistAfter(func() error { calls += "apply "; return nil }, func() error { calls += "persist "; return failure }, func() error { calls += "undo"; return nil })
	if !errors.Is(err, failure) || calls != "apply persist undo" {
		t.Fatalf("got %v and %q", err, calls)
	}
	calls = ""
	err = persistAfter(func() error { return failure }, func() error { calls += "persist"; return nil }, func() error { calls += "undo"; return nil })
	if !errors.Is(err, failure) || calls != "" {
		t.Fatalf("failed apply must not persist: %v, %q", err, calls)
	}
}
