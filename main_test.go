package main

import (
	"os"
	"path/filepath"
	"testing"
)

func testServer(t *testing.T) *server {
	t.Helper()
	dir := t.TempDir()
	if real, err := filepath.EvalSymlinks(dir); err == nil {
		dir = real
	}
	return &server{workspace: dir, pending: map[string]*Approval{}, changed: map[string]bool{}}
}

func TestSafeTargetRejectsOutside(t *testing.T) {
	s := testServer(t)
	for _, p := range []string{"../evil.md", "/tmp/evil.md", "a/../../evil.md", ".git/config.md", ".env", "run.exe"} {
		if _, _, err := s.safeTarget(p); err == nil {
			t.Errorf("拒否されるべきパスが通った: %s", p)
		}
	}
	if _, _, err := s.safeTarget("docs/note.md"); err != nil {
		t.Errorf("正常なパスが拒否された: %v", err)
	}
}

func TestApprovalDoesNotWriteBeforeApprove(t *testing.T) {
	s := testServer(t)
	ap, err := s.makeApproval("kovex-output.md", "hello")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(s.workspace, "kovex-output.md")); !os.IsNotExist(err) {
		t.Fatal("承認前にファイルが書かれている")
	}
	if ap.Exists {
		t.Fatal("新規ファイルなのにExists=true")
	}
}
