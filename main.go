// Kovex Code — 設定ゼロですぐ使える、マルチエージェント司令室GUI (Phase 1 MVP)
//
// ローカルWebUI方式。Go標準ライブラリのみ、依存ゼロ。
// 127.0.0.1 のみで待ち受け、ファイル書き込みは人間の承認後にだけ行う。
// BYOKのAPIキーはリクエスト処理中だけメモリに保持し、保存もログ出力もしない。
package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"embed"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

//go:embed web
var webFS embed.FS

const (
	maxBodyBytes    = 1 << 20 // 1 MiB
	maxFileBytes    = 200 << 10
	defaultBudget   = 4000
	ollamaTagsURL   = "http://127.0.0.1:11434/api/tags"
	ollamaBaseURL   = "http://127.0.0.1:11434/v1"
	openAIBaseURL   = "https://api.openai.com/v1"
	modelTimeout    = 120 * time.Second
	ollamaProbeWait = 800 * time.Millisecond
)

// ---------- 型 ----------

type AgentConfig struct {
	Name    string `json:"name"`
	Role    string `json:"role"`   // planner | coder
	Source  string `json:"source"` // demo | byok | local
	Model   string `json:"model"`
	BaseURL string `json:"baseUrl"`
	APIKey  string `json:"apiKey"` // 保存・ログ出力禁止
}

type Message struct {
	From string `json:"from"`
	Kind string `json:"kind"` // system | agent | meeting
	Text string `json:"text"`
	Time string `json:"time"`
}

type Approval struct {
	ID         string `json:"id"`
	Path       string `json:"path"`
	OldContent string `json:"oldContent"`
	NewContent string `json:"newContent"`
	Exists     bool   `json:"exists"`
}

type runRequest struct {
	Task         string        `json:"task"`
	BudgetTokens int           `json:"budgetTokens"`
	Agents       []AgentConfig `json:"agents"`
}

type runResponse struct {
	Messages      []Message `json:"messages"`
	Approval      *Approval `json:"approval,omitempty"`
	UsageEstimate int       `json:"usageEstimate"`
	BudgetTokens  int       `json:"budgetTokens"`
	ChangedFiles  []string  `json:"changedFiles"`
}

type approveRequest struct {
	ID      string `json:"id"`
	Approve bool   `json:"approve"`
}

type server struct {
	workspace string // 絶対パス
	mu        sync.Mutex
	pending   map[string]*Approval
	changed   map[string]bool
	client    *http.Client
}

func main() {
	addr := flag.String("addr", "127.0.0.1:3737", "待ち受けアドレス（ループバックのみ）")
	ws := flag.String("workspace", "workspace-demo", "作業フォルダ（この中だけ書き込める）")
	flag.Parse()

	host, _, err := net.SplitHostPort(*addr)
	if err != nil || !isLoopback(host) {
		log.Fatalf("待ち受けはループバックのみです: %s", *addr)
	}
	abs, err := filepath.Abs(*ws)
	if err != nil {
		log.Fatal(err)
	}
	if err := os.MkdirAll(abs, 0o755); err != nil {
		log.Fatal(err)
	}
	// シンボリックリンク越しの脱出を防ぐため実パスに解決する
	if real, err := filepath.EvalSymlinks(abs); err == nil {
		abs = real
	}

	s := &server{
		workspace: abs,
		pending:   map[string]*Approval{},
		changed:   map[string]bool{},
		client:    &http.Client{Timeout: modelTimeout},
	}

	mux := http.NewServeMux()
	webRoot, _ := fs.Sub(webFS, "web")
	mux.Handle("/", http.FileServer(http.FS(webRoot)))
	mux.HandleFunc("/api/status", s.handleStatus)
	mux.HandleFunc("/api/run", s.handleRun)
	mux.HandleFunc("/api/approve", s.handleApprove)

	log.Printf("Kovex Code 司令室: http://%s  作業フォルダ: %s", *addr, abs)
	srv := &http.Server{
		Addr:              *addr,
		Handler:           securityHeaders(mux),
		ReadHeaderTimeout: 10 * time.Second,
	}
	log.Fatal(srv.ListenAndServe())
}

func isLoopback(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Referrer-Policy", "no-referrer")
		next.ServeHTTP(w, r)
	})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func now() string { return time.Now().Format("15:04:05") }

func estimateTokens(s string) int {
	// 粗い推定。日本語は1文字≒1トークン寄り、英字は4文字≒1トークン。
	n := 0
	for _, r := range s {
		if r < 128 {
			n++
		} else {
			n += 4
		}
	}
	return n/4 + 1
}

// ---------- /api/status ----------

func (s *server) handleStatus(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "GETのみ"})
		return
	}
	models, available := s.probeOllama(r.Context())
	writeJSON(w, http.StatusOK, map[string]any{
		"workspace":    s.workspace,
		"ollama":       map[string]any{"available": available, "models": models},
		"changedFiles": s.changedFiles(),
	})
}

func (s *server) probeOllama(ctx context.Context) ([]string, bool) {
	ctx, cancel := context.WithTimeout(ctx, ollamaProbeWait)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, ollamaTagsURL, nil)
	if err != nil {
		return nil, false
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return nil, false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, false
	}
	var body struct {
		Models []struct {
			Name string `json:"name"`
		} `json:"models"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&body); err != nil {
		return nil, false
	}
	names := make([]string, 0, len(body.Models))
	for _, m := range body.Models {
		names = append(names, m.Name)
	}
	return names, true
}

// ---------- /api/run ----------

func (s *server) handleRun(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "POSTのみ"})
		return
	}
	var req runRequest
	dec := json.NewDecoder(io.LimitReader(r.Body, maxBodyBytes))
	if err := dec.Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "JSONが読めません"})
		return
	}
	req.Task = strings.TrimSpace(req.Task)
	if req.Task == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "タスクを入力してください"})
		return
	}
	if req.BudgetTokens <= 0 {
		req.BudgetTokens = defaultBudget
	}
	planner, coder, err := pickAgents(req.Agents)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}

	msgs := []Message{
		{From: "司令室", Kind: "meeting", Time: now(),
			Text: fmt.Sprintf("会議招集: %s（計画）と %s（実装）。予算上限 %d トークン。", planner.Name, coder.Name, req.BudgetTokens)},
		{From: "あなた", Kind: "agent", Time: now(), Text: req.Task},
	}
	usage := estimateTokens(req.Task)

	// 1) 計画エージェント
	plan, err := s.askPlanner(r.Context(), planner, req)
	if err != nil {
		msgs = append(msgs, Message{From: "司令室", Kind: "system", Time: now(),
			Text: "計画エージェントでエラー: " + err.Error()})
		writeJSON(w, http.StatusOK, runResponse{Messages: msgs, UsageEstimate: usage, BudgetTokens: req.BudgetTokens, ChangedFiles: s.changedFiles()})
		return
	}
	usage += estimateTokens(plan)
	msgs = append(msgs, Message{From: planner.Name, Kind: "agent", Time: now(), Text: plan})

	if usage > req.BudgetTokens {
		msgs = append(msgs, Message{From: "司令室", Kind: "system", Time: now(),
			Text: fmt.Sprintf("予算上限（%d）に達したため、実装前に停止しました（推定 %d）。", req.BudgetTokens, usage)})
		writeJSON(w, http.StatusOK, runResponse{Messages: msgs, UsageEstimate: usage, BudgetTokens: req.BudgetTokens, ChangedFiles: s.changedFiles()})
		return
	}

	// 2) 実装エージェント（ファイル提案つき）
	proposal, err := s.askCoder(r.Context(), coder, req, plan)
	if err != nil {
		msgs = append(msgs, Message{From: "司令室", Kind: "system", Time: now(),
			Text: "実装エージェントでエラー: " + err.Error()})
		writeJSON(w, http.StatusOK, runResponse{Messages: msgs, UsageEstimate: usage, BudgetTokens: req.BudgetTokens, ChangedFiles: s.changedFiles()})
		return
	}
	usage += estimateTokens(proposal.Message + proposal.Content)
	msgs = append(msgs, Message{From: coder.Name, Kind: "agent", Time: now(), Text: proposal.Message})

	resp := runResponse{Messages: msgs, UsageEstimate: usage, BudgetTokens: req.BudgetTokens, ChangedFiles: s.changedFiles()}
	if proposal.Path != "" {
		ap, err := s.makeApproval(proposal.Path, proposal.Content)
		if err != nil {
			resp.Messages = append(resp.Messages, Message{From: "司令室", Kind: "system", Time: now(),
				Text: "ファイル提案を却下しました: " + err.Error()})
		} else {
			resp.Approval = ap
			resp.Messages = append(resp.Messages, Message{From: "司令室", Kind: "system", Time: now(),
				Text: "承認カードを出しました。承認するまでファイルは書きません。"})
		}
	}
	writeJSON(w, http.StatusOK, resp)
}

func pickAgents(agents []AgentConfig) (planner, coder AgentConfig, err error) {
	foundP, foundC := false, false
	for _, a := range agents {
		switch a.Role {
		case "planner":
			planner, foundP = a, true
		case "coder":
			coder, foundC = a, true
		}
	}
	if !foundP || !foundC {
		return planner, coder, fmt.Errorf("計画と実装の2体が必要です")
	}
	if planner.Name == "" {
		planner.Name = "計画エージェント"
	}
	if coder.Name == "" {
		coder.Name = "実装エージェント"
	}
	return planner, coder, nil
}

// ---------- エージェント実行 ----------

type fileProposal struct {
	Message string `json:"message"`
	Path    string `json:"path"`
	Content string `json:"content"`
}

func (s *server) askPlanner(ctx context.Context, a AgentConfig, req runRequest) (string, error) {
	if a.Source == "demo" || a.Source == "" {
		return fmt.Sprintf("計画を立てました。\n1. タスク「%s」を小さく分ける\n2. まず成果物を1ファイルにまとめる\n3. 承認カードで人間に確認してもらう\n実装エージェント、よろしく。", req.Task), nil
	}
	prompt := "あなたは計画担当エージェントです。次のタスクの実行計画を、短い箇条書きで日本語で示してください。\n\nタスク: " + req.Task
	return s.chat(ctx, a, prompt, req.BudgetTokens/2)
}

func (s *server) askCoder(ctx context.Context, a AgentConfig, req runRequest, plan string) (fileProposal, error) {
	if a.Source == "demo" || a.Source == "" {
		content := fmt.Sprintf("# Kovex Code 成果物\n\n## タスク\n%s\n\n## 計画\n%s\n\n## メモ\nデモモードで生成しました。BYOKかローカルAIに切り替えると、実際のモデルが実装します。\n", req.Task, plan)
		return fileProposal{
			Message: "計画に沿って `kovex-output.md` に成果物をまとめました。内容を確認して承認してください。",
			Path:    "kovex-output.md",
			Content: content,
		}, nil
	}
	prompt := "あなたは実装担当エージェントです。計画に沿って成果物ファイルを作ってください。\n" +
		"出力はJSONだけにしてください。形式: {\"message\":\"説明\",\"path\":\"相対パス\",\"content\":\"ファイル全文\"}\n" +
		"ファイルが不要な場合は path を空文字にしてください。\n\nタスク: " + req.Task + "\n\n計画:\n" + plan
	raw, err := s.chat(ctx, a, prompt, req.BudgetTokens/2)
	if err != nil {
		return fileProposal{}, err
	}
	var p fileProposal
	if err := json.Unmarshal([]byte(extractJSON(raw)), &p); err != nil {
		// JSONで返らなかった場合は、文章だけをメッセージとして扱う
		return fileProposal{Message: raw}, nil
	}
	if p.Message == "" {
		p.Message = "提案を作成しました。"
	}
	return p, nil
}

func extractJSON(s string) string {
	start := strings.Index(s, "{")
	end := strings.LastIndex(s, "}")
	if start < 0 || end <= start {
		return s
	}
	return s[start : end+1]
}

// chat は OpenAI互換 /chat/completions を呼ぶ。BYOKとOllama共通。
func (s *server) chat(ctx context.Context, a AgentConfig, prompt string, maxTokens int) (string, error) {
	base := strings.TrimRight(strings.TrimSpace(a.BaseURL), "/")
	model := strings.TrimSpace(a.Model)
	switch a.Source {
	case "local":
		if base == "" {
			base = ollamaBaseURL
		}
		if model == "" {
			return "", fmt.Errorf("ローカルAIのモデル名を指定してください（Ollamaで取得済みのもの）")
		}
	case "byok":
		if base == "" {
			base = openAIBaseURL
		}
		if model == "" {
			return "", fmt.Errorf("BYOKのモデル名を指定してください")
		}
		if strings.TrimSpace(a.APIKey) == "" {
			return "", fmt.Errorf("BYOKのAPIキーが未入力です")
		}
	default:
		return "", fmt.Errorf("未対応のモデルソースです: %s", a.Source)
	}
	if maxTokens <= 0 {
		maxTokens = 1000
	}
	if maxTokens > 8000 {
		maxTokens = 8000
	}

	payload := map[string]any{
		"model":      model,
		"max_tokens": maxTokens,
		"messages": []map[string]string{
			{"role": "user", "content": prompt},
		},
	}
	body, _ := json.Marshal(payload)
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/chat/completions", bytes.NewReader(body))
	if err != nil {
		return "", fmt.Errorf("接続先URLが不正です")
	}
	httpReq.Header.Set("Content-Type", "application/json")
	if a.Source == "byok" {
		httpReq.Header.Set("Authorization", "Bearer "+strings.TrimSpace(a.APIKey))
	}
	resp, err := s.client.Do(httpReq)
	if err != nil {
		return "", fmt.Errorf("モデルに接続できませんでした（%s）", base)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("モデルAPIがエラーを返しました（HTTP %d）", resp.StatusCode)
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

// ---------- 承認と安全な書き込み ----------

var allowedExt = map[string]bool{
	".md": true, ".txt": true, ".go": true, ".js": true, ".css": true,
	".html": true, ".json": true, ".py": true, ".rs": true, ".toml": true,
	".yaml": true, ".yml": true, ".sh": true, ".c": true, ".cpp": true,
	".h": true, ".java": true, ".rb": true, ".nim": true, ".nexa": true,
}

// safeTarget は作業フォルダ内の安全な書き込み先だけを返す。
func (s *server) safeTarget(rel string) (string, string, error) {
	rel = strings.TrimSpace(rel)
	if rel == "" {
		return "", "", fmt.Errorf("パスが空です")
	}
	if filepath.IsAbs(rel) {
		return "", "", fmt.Errorf("絶対パスは禁止です: %s", rel)
	}
	clean := filepath.Clean(rel)
	if clean == "." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) || clean == ".." {
		return "", "", fmt.Errorf("作業フォルダ外への書き込みは禁止です: %s", rel)
	}
	for _, part := range strings.Split(clean, string(filepath.Separator)) {
		if part == ".git" || strings.HasPrefix(part, ".env") {
			return "", "", fmt.Errorf("保護されたパスへの書き込みは禁止です: %s", rel)
		}
	}
	if !allowedExt[strings.ToLower(filepath.Ext(clean))] {
		return "", "", fmt.Errorf("許可されていない拡張子です: %s", rel)
	}
	target := filepath.Join(s.workspace, clean)
	relToWS, err := filepath.Rel(s.workspace, target)
	if err != nil || strings.HasPrefix(relToWS, "..") {
		return "", "", fmt.Errorf("作業フォルダ外への書き込みは禁止です: %s", rel)
	}
	// 既存の親ディレクトリがシンボリックリンクで外を指していないか確認
	if parent, err := filepath.EvalSymlinks(filepath.Dir(target)); err == nil {
		if r, err := filepath.Rel(s.workspace, parent); err != nil || strings.HasPrefix(r, "..") {
			return "", "", fmt.Errorf("シンボリックリンク経由の作業フォルダ外書き込みは禁止です: %s", rel)
		}
	}
	return target, clean, nil
}

func (s *server) makeApproval(rel, content string) (*Approval, error) {
	if len(content) > maxFileBytes {
		return nil, fmt.Errorf("ファイルが大きすぎます（上限 %d バイト）", maxFileBytes)
	}
	target, clean, err := s.safeTarget(rel)
	if err != nil {
		return nil, err
	}
	ap := &Approval{Path: clean, NewContent: content}
	if old, err := os.ReadFile(target); err == nil {
		ap.Exists = true
		ap.OldContent = string(old)
	}
	idBytes := make([]byte, 8)
	if _, err := rand.Read(idBytes); err != nil {
		return nil, err
	}
	ap.ID = hex.EncodeToString(idBytes)
	s.mu.Lock()
	s.pending[ap.ID] = ap
	s.mu.Unlock()
	return ap, nil
}

func (s *server) handleApprove(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "POSTのみ"})
		return
	}
	var req approveRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, maxBodyBytes)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "JSONが読めません"})
		return
	}
	s.mu.Lock()
	ap, ok := s.pending[req.ID]
	if ok {
		delete(s.pending, req.ID)
	}
	s.mu.Unlock()
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "承認カードが見つかりません（期限切れの可能性）"})
		return
	}
	if !req.Approve {
		writeJSON(w, http.StatusOK, map[string]any{
			"approved": false, "path": ap.Path, "changedFiles": s.changedFiles(),
			"message": "却下しました。ファイルは書いていません。",
		})
		return
	}
	// 承認時点でもう一度安全確認してから書く
	target, clean, err := s.safeTarget(ap.Path)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "フォルダを作成できませんでした"})
		return
	}
	if err := os.WriteFile(target, []byte(ap.NewContent), 0o644); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "ファイルを書けませんでした"})
		return
	}
	s.mu.Lock()
	s.changed[clean] = true
	s.mu.Unlock()
	writeJSON(w, http.StatusOK, map[string]any{
		"approved": true, "path": clean, "changedFiles": s.changedFiles(),
		"message": clean + " に書き込みました。",
	})
}

func (s *server) changedFiles() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]string, 0, len(s.changed))
	for f := range s.changed {
		out = append(out, f)
	}
	sort.Strings(out)
	return out
}
