package desktop_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Curtion/esp32-airdrop/pc/internal/desktop"
	"github.com/Curtion/esp32-airdrop/pc/internal/session"
	"github.com/Curtion/esp32-airdrop/pc/internal/simulator"
	"github.com/Curtion/esp32-airdrop/pc/internal/wire"
	"github.com/egoist/mygo/ui"
)

func offlineHistory(t *testing.T, dir string, shell *fileShell) (*session.Controller, *ui.Tester, func()) {
	t.Helper()
	c := session.New(simulator.New(), dir)
	screen := desktop.New(c)
	screen.Files = shell
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); c.Run(ctx) }()
	return c, ui.NewTester(screen.View, 460, 680), func() { cancel(); <-done }
}

func seedHistory(t *testing.T, dir string, records ...session.TransferRecord) {
	t.Helper()
	data, err := json.Marshal(records)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "history.json"), data, 0600); err != nil {
		t.Fatal(err)
	}
}

func TestRecentTransfersShowFilesAndReasonsOffline(t *testing.T) {
	cfg := t.TempDir()
	peer := wire.Peer{Name: "书房 Mac"}
	at := time.Date(2026, 12, 6, 13, 14, 0, 0, time.Local)
	seedHistory(t, cfg,
		session.TransferRecord{ID: "s", Direction: session.Sending, Peer: peer, Name: "报告.pdf", FileCount: 1, Total: 4096, Status: "failed", Detail: "苹果设备拒绝接收", Completed: at.Add(time.Minute)},
		session.TransferRecord{ID: "r", Direction: session.Receiving, Peer: peer, Name: "照片.jpg", FileCount: 2, Total: 1024, Paths: []string{"照片.jpg", "图.jpg"}, Status: "success", Completed: at})
	c, tt, stop := offlineHistory(t, cfg, &fileShell{})
	defer stop()
	waitText(t, c, tt, "最近传输", "报告.pdf", "照片.jpg 等 2 个文件", "书房 Mac", "苹果设备拒绝接收", "1.0 KiB", "12-06 13:14", "打开文件", "在文件夹中显示")
}

func TestRecentFileActionsUseFirstPublishedPathAndExplainMissingFiles(t *testing.T) {
	cfg, dest := t.TempDir(), t.TempDir()
	first := filepath.Join(dest, "照片 (1).jpg")
	if err := os.WriteFile(first, []byte("image"), 0600); err != nil {
		t.Fatal(err)
	}
	seedHistory(t, cfg, session.TransferRecord{ID: "r", Direction: session.Receiving, Name: filepath.Base(first), FileCount: 2, Total: 9, Paths: []string{first, filepath.Join(dest, "另一张.jpg")}, Status: "success", Completed: time.Now()})
	shell := &fileShell{}
	c, tt, stop := offlineHistory(t, cfg, shell)
	defer stop()
	waitText(t, c, tt, "打开文件")
	if err := tt.Click("打开文件"); err != nil {
		t.Fatal(err)
	}
	if shell.opened != first {
		t.Fatalf("opened %q, want first published file %q", shell.opened, first)
	}
	if err := tt.Click("在文件夹中显示"); err != nil {
		t.Fatal(err)
	}
	if shell.revealed != first {
		t.Fatalf("revealed %q, want first published file %q", shell.revealed, first)
	}
	if err := os.Remove(first); err != nil {
		t.Fatal(err)
	}
	shell.opened = ""
	if err := tt.Click("打开文件"); err != nil {
		t.Fatal(err)
	}
	waitText(t, c, tt, "文件已被移动或删除")
	if shell.opened != "" {
		t.Fatalf("shell opened missing %q", shell.opened)
	}
}

func TestClearRecentTransfersPersistsEmptyListAndPreservesFiles(t *testing.T) {
	cfg := t.TempDir()
	path := filepath.Join(t.TempDir(), "原文件.txt")
	if err := os.WriteFile(path, []byte("保留"), 0600); err != nil {
		t.Fatal(err)
	}
	seedHistory(t, cfg, session.TransferRecord{ID: "s", Direction: session.Sending, Name: filepath.Base(path), FileCount: 1, Paths: []string{path}, Status: "success", Completed: time.Now()})
	c, tt, stop := offlineHistory(t, cfg, &fileShell{})
	defer stop()
	waitText(t, c, tt, "原文件.txt")
	if err := tt.Click("清空记录"); err != nil {
		t.Fatal(err)
	}
	waitText(t, c, tt, "暂无传输记录")
	stop()
	offline, view, stopOffline := offlineHistory(t, cfg, &fileShell{})
	stopOffline()
	waitText(t, offline, view, "暂无传输记录")
	if rows := offline.History().Records; len(rows) != 0 {
		t.Fatalf("history restored after clear: %+v", rows)
	}
	files, err := os.ReadFile(path)
	if err != nil || string(files) != "保留" {
		t.Fatalf("original file after clear: %q %v", files, err)
	}
	raw, err := os.ReadFile(filepath.Join(cfg, "history.json"))
	if err != nil || strings.TrimSpace(string(raw)) != "[]" {
		t.Fatalf("persisted empty list %q %v", raw, err)
	}
}
