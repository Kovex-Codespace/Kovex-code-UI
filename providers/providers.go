// Package providers は、Kovex Code のモデルプロバイダ接続だけを担当する。
//
// このパッケージは公開リポジトリ Kovex-code-UI にも同じコードで公開している。
// APIキーを扱うコードは、公開して誰でも監査できる形でなければ信頼性がないためである。
//
// キーの扱い（このパッケージの約束）:
//   - キーは保存しない（ファイル・DB・環境変数への書き込みをしない）
//   - キーをログに出さない（エラー文にも含めない）
//   - キーは、ユーザーが選んだプロバイダの公式APIへ、認証ヘッダーとして
//     直接送るだけ。それ以外の送信先には送らない
//   - キーをURLのクエリ文字列に入れない（ログに残るため）
package providers

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
)

// 対応プロバイダ。
const (
	Anthropic  = "anthropic"  // Claude（Anthropic Messages API）
	OpenAI     = "openai"     // GPT（OpenAI Chat Completions API）
	Gemini     = "gemini"     // Gemini（Google Generative Language API）
	Compatible = "compatible" // OpenAI互換API（任意の接続先URL）
	Local      = "local"      // ローカルAI（OllamaのOpenAI互換API、キー不要）
)

// Config は1回の接続に必要な設定。APIKeyはメモリ上でのみ保持すること。
type Config struct {
	Provider string // anthropic | openai | gemini | compatible | local
	Model    string
	BaseURL  string // 空ならプロバイダ既定の公式API
	APIKey   string // 保存・ログ出力禁止
}

const (
	anthropicBaseURL = "https://api.anthropic.com"
	openAIBaseURL    = "https://api.openai.com/v1"
	geminiBaseURL    = "https://generativelanguage.googleapis.com"
	ollamaBaseURL    = "http://127.0.0.1:11434/v1"
	anthropicVersion = "2023-06-01"
	maxResponseBytes = 4 << 20
)

// Chat はプロンプトを1回送り、モデルの返答テキストを返す。
// client にはタイムアウト付きの http.Client を渡すこと。
func Chat(ctx context.Context, client *http.Client, cfg Config, prompt string, maxTokens int) (string, error) {
	if strings.TrimSpace(cfg.Model) == "" {
		return "", fmt.Errorf("モデル名を指定してください")
	}
	if maxTokens <= 0 {
		maxTokens = 1000
	}
	if maxTokens > 8000 {
		maxTokens = 8000
	}
	switch cfg.Provider {
	case Anthropic:
		return chatAnthropic(ctx, client, cfg, prompt, maxTokens)
	case OpenAI, Compatible, Local, "byok": // byok は旧名称（OpenAI互換として扱う）
		return chatOpenAICompatible(ctx, client, cfg, prompt, maxTokens)
	case Gemini:
		return chatGemini(ctx, client, cfg, prompt, maxTokens)
	default:
		return "", fmt.Errorf("未対応のモデルソースです: %s", cfg.Provider)
	}
}

func baseURL(cfg Config, fallback string) string {
	if b := strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/"); b != "" {
		return b
	}
	return fallback
}

func requireKey(cfg Config) error {
	if strings.TrimSpace(cfg.APIKey) == "" {
		return fmt.Errorf("APIキーが未入力です")
	}
	return nil
}

func postJSON(ctx context.Context, client *http.Client, url string, headers map[string]string, payload any) ([]byte, error) {
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("接続先URLが不正です")
	}
	req.Header.Set("Content-Type", "application/json")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := client.Do(req)
	if err != nil {
		// err にはURLが含まれることがあるため、そのまま返さない
		return nil, fmt.Errorf("モデルに接続できませんでした")
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
	if resp.StatusCode != http.StatusOK {
		// 応答本文は返さない（キーや入力が反射される可能性を避ける）
		return nil, fmt.Errorf("モデルAPIがエラーを返しました（HTTP %d）", resp.StatusCode)
	}
	return raw, nil
}

// --- Anthropic（Claude）: POST /v1/messages、x-api-key ヘッダー ---

func chatAnthropic(ctx context.Context, client *http.Client, cfg Config, prompt string, maxTokens int) (string, error) {
	if err := requireKey(cfg); err != nil {
		return "", err
	}
	payload := map[string]any{
		"model":      cfg.Model,
		"max_tokens": maxTokens,
		"messages":   []map[string]string{{"role": "user", "content": prompt}},
	}
	raw, err := postJSON(ctx, client, baseURL(cfg, anthropicBaseURL)+"/v1/messages",
		map[string]string{
			"x-api-key":         strings.TrimSpace(cfg.APIKey),
			"anthropic-version": anthropicVersion,
		}, payload)
	if err != nil {
		return "", err
	}
	var parsed struct {
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return "", fmt.Errorf("モデル応答を解釈できませんでした")
	}
	var sb strings.Builder
	for _, c := range parsed.Content {
		if c.Type == "text" {
			sb.WriteString(c.Text)
		}
	}
	if sb.Len() == 0 {
		return "", fmt.Errorf("モデル応答を解釈できませんでした")
	}
	return strings.TrimSpace(sb.String()), nil
}

// --- OpenAI / OpenAI互換 / Ollama: POST /chat/completions、Bearer認証 ---

func chatOpenAICompatible(ctx context.Context, client *http.Client, cfg Config, prompt string, maxTokens int) (string, error) {
	fallback := openAIBaseURL
	if cfg.Provider == Local {
		fallback = ollamaBaseURL
	} else if err := requireKey(cfg); err != nil {
		return "", err
	}
	payload := map[string]any{
		"model":      cfg.Model,
		"max_tokens": maxTokens,
		"messages":   []map[string]string{{"role": "user", "content": prompt}},
	}
	headers := map[string]string{}
	if k := strings.TrimSpace(cfg.APIKey); k != "" {
		headers["Authorization"] = "Bearer " + k
	}
	raw, err := postJSON(ctx, client, baseURL(cfg, fallback)+"/chat/completions", headers, payload)
	if err != nil {
		return "", err
	}
	var parsed struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil || len(parsed.Choices) == 0 {
		return "", fmt.Errorf("モデル応答を解釈できませんでした")
	}
	return strings.TrimSpace(parsed.Choices[0].Message.Content), nil
}

// --- Gemini: POST /v1beta/models/{model}:generateContent、x-goog-api-key ヘッダー ---
// キーをURLクエリに入れない（アクセスログ等に残るため）。

func chatGemini(ctx context.Context, client *http.Client, cfg Config, prompt string, maxTokens int) (string, error) {
	if err := requireKey(cfg); err != nil {
		return "", err
	}
	payload := map[string]any{
		"contents": []map[string]any{
			{"parts": []map[string]string{{"text": prompt}}},
		},
		"generationConfig": map[string]any{"maxOutputTokens": maxTokens},
	}
	endpoint := baseURL(cfg, geminiBaseURL) + "/v1beta/models/" +
		url.PathEscape(strings.TrimSpace(cfg.Model)) + ":generateContent"
	raw, err := postJSON(ctx, client, endpoint,
		map[string]string{"x-goog-api-key": strings.TrimSpace(cfg.APIKey)}, payload)
	if err != nil {
		return "", err
	}
	var parsed struct {
		Candidates []struct {
			Content struct {
				Parts []struct {
					Text string `json:"text"`
				} `json:"parts"`
			} `json:"content"`
		} `json:"candidates"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil || len(parsed.Candidates) == 0 {
		return "", fmt.Errorf("モデル応答を解釈できませんでした")
	}
	var sb strings.Builder
	for _, p := range parsed.Candidates[0].Content.Parts {
		sb.WriteString(p.Text)
	}
	if sb.Len() == 0 {
		return "", fmt.Errorf("モデル応答を解釈できませんでした")
	}
	return strings.TrimSpace(sb.String()), nil
}
