package providers

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// モックサーバーで各プロバイダの要求形式（パス・認証ヘッダー・本文）を確認する。
// 実キーでの検証ではない。

func TestAnthropicFormat(t *testing.T) {
	var gotPath, gotKey, gotVersion string
	var gotBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotKey = r.Header.Get("x-api-key")
		gotVersion = r.Header.Get("anthropic-version")
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &gotBody)
		w.Write([]byte(`{"content":[{"type":"text","text":"こんにちは"}]}`))
	}))
	defer srv.Close()

	out, err := Chat(context.Background(), &http.Client{Timeout: 5 * time.Second},
		Config{Provider: Anthropic, Model: "claude-test", BaseURL: srv.URL, APIKey: "test-key"},
		"やあ", 100)
	if err != nil {
		t.Fatal(err)
	}
	if out != "こんにちは" || gotPath != "/v1/messages" || gotKey != "test-key" || gotVersion == "" {
		t.Fatalf("形式が違う: out=%q path=%q key=%q version=%q", out, gotPath, gotKey, gotVersion)
	}
	if gotBody["model"] != "claude-test" {
		t.Fatalf("modelが違う: %v", gotBody["model"])
	}
}

func TestOpenAIFormat(t *testing.T) {
	var gotPath, gotAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotAuth = r.Header.Get("Authorization")
		w.Write([]byte(`{"choices":[{"message":{"content":"hello"}}]}`))
	}))
	defer srv.Close()

	out, err := Chat(context.Background(), &http.Client{Timeout: 5 * time.Second},
		Config{Provider: OpenAI, Model: "gpt-test", BaseURL: srv.URL + "/v1", APIKey: "test-key"},
		"hi", 100)
	if err != nil {
		t.Fatal(err)
	}
	if out != "hello" || gotPath != "/v1/chat/completions" || gotAuth != "Bearer test-key" {
		t.Fatalf("形式が違う: out=%q path=%q auth=%q", out, gotPath, gotAuth)
	}
}

func TestGeminiFormatKeyNotInURL(t *testing.T) {
	var gotPath, gotKey, gotQuery string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotQuery = r.URL.RawQuery
		gotKey = r.Header.Get("x-goog-api-key")
		w.Write([]byte(`{"candidates":[{"content":{"parts":[{"text":"やあ"}]}}]}`))
	}))
	defer srv.Close()

	out, err := Chat(context.Background(), &http.Client{Timeout: 5 * time.Second},
		Config{Provider: Gemini, Model: "gemini-test", BaseURL: srv.URL, APIKey: "test-key"},
		"hi", 100)
	if err != nil {
		t.Fatal(err)
	}
	if out != "やあ" || gotKey != "test-key" {
		t.Fatalf("形式が違う: out=%q key=%q", out, gotKey)
	}
	if !strings.HasSuffix(gotPath, "/v1beta/models/gemini-test:generateContent") {
		t.Fatalf("パスが違う: %q", gotPath)
	}
	if strings.Contains(gotQuery, "test-key") {
		t.Fatal("キーがURLクエリに入っている")
	}
}

func TestLocalNoKeyNeeded(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			t.Error("ローカルAIに認証ヘッダーが付いている")
		}
		w.Write([]byte(`{"choices":[{"message":{"content":"local"}}]}`))
	}))
	defer srv.Close()

	out, err := Chat(context.Background(), &http.Client{Timeout: 5 * time.Second},
		Config{Provider: Local, Model: "qwen-test", BaseURL: srv.URL + "/v1"}, "hi", 100)
	if err != nil || out != "local" {
		t.Fatalf("out=%q err=%v", out, err)
	}
}

func TestMissingKeyRejected(t *testing.T) {
	for _, p := range []string{Anthropic, OpenAI, Gemini, Compatible} {
		_, err := Chat(context.Background(), http.DefaultClient,
			Config{Provider: p, Model: "m"}, "hi", 10)
		if err == nil {
			t.Errorf("%s: キー無しが通った", p)
		}
	}
}
