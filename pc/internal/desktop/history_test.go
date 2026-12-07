package desktop_test

import (
	"context"
	"encoding/json"
	"fmt"
	"image/color"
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

func offlineHistory(t *testing.T, dir string, shell *fileShell) (*session.Controller, *windowTester, func()) {
	t.Helper()
	c := session.New(simulator.New(), dir)
	screen := desktop.New(c)
	screen.Files = shell
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); c.Run(ctx) }()
	return c, newWindowTester(screen, 460, 680), func() { cancel(); <-done }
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
	waitText(t, c, tt, "最近传输", "报告.pdf", "照片.jpg 等 2 个文件", "书房 Mac", "苹果设备拒绝接收", "1.0 KiB", "12-06 13:14")
	// Hovering a succeeded row reveals compact inline file actions without adding a third row.
	row, ok := tt.Find("照片.jpg 等 2 个文件")
	if !ok {
		t.Fatal("missing succeeded history row")
	}
	tt.MoveTo(ui.Point{X: row.X + row.W/2, Y: row.Y + row.H/2})
	waitText(t, c, tt, "打开文件", "在文件夹中显示")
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
	waitText(t, c, tt, "照片 (1).jpg 等 2 个文件")
	hoverRow := func() {
		t.Helper()
		row, ok := tt.Find("照片 (1).jpg 等 2 个文件")
		if !ok {
			t.Fatal("missing history row")
		}
		tt.MoveTo(ui.Point{X: row.X + row.W/2, Y: row.Y + row.H/2})
		waitText(t, c, tt, "打开文件", "在文件夹中显示")
	}
	hoverRow()
	if err := tt.Click("打开文件"); err != nil {
		t.Fatal(err)
	}
	if shell.opened != first {
		t.Fatalf("opened %q, want first published file %q", shell.opened, first)
	}
	hoverRow()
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
	hoverRow()
	if err := tt.Click("打开文件"); err != nil {
		t.Fatal(err)
	}
	waitText(t, c, tt, "文件已被移动或删除")
	if shell.opened != "" {
		t.Fatalf("shell opened missing %q", shell.opened)
	}
}

func TestCompactHistoryShowsManyRowsAndHugsShortListsWithoutBlankTail(t *testing.T) {
	base := time.Date(2026, 12, 6, 10, 0, 0, 0, time.Local)
	// Short list: 2 items must end cleanly with no trailing white card space below row 2.
	shortCfg := t.TempDir()
	seedHistory(t, shortCfg,
		session.TransferRecord{ID: "r1", Direction: session.Receiving, Peer: wire.Peer{Name: "书房 Mac"}, Name: "第一项.jpg", FileCount: 1, Total: 2048, Paths: []string{"第一项.jpg"}, Status: "success", Completed: base},
		session.TransferRecord{ID: "r2", Direction: session.Sending, Peer: wire.Peer{Name: "书房 Mac"}, Name: "第二项.pdf", FileCount: 1, Total: 4096, Paths: []string{"第二项.pdf"}, Status: "success", Completed: base.Add(-time.Minute)},
	)
	c1, tt1, stop1 := offlineHistory(t, shortCfg, &fileShell{})
	defer stop1()
	tt1.SetDark(false)
	waitText(t, c1, tt1, "第一项.jpg", "第二项.pdf")
	r1, ok1 := tt1.Find("第一项.jpg")
	r2, ok2 := tt1.Find("第二项.pdf")
	if !ok1 || !ok2 {
		t.Fatal("missing short history rows")
	}
	pitch := r2.Y - r1.Y
	if pitch > 48 {
		t.Fatalf("history row pitch %.1f DIP is too tall (want <= 48)", pitch)
	}
	// Just below the bottom border of row 2, the canvas background should show (no blank white tail).
	belowY := int(r2.Y + pitch + 4)
	canvasBG := color.RGBA{0xf4, 0xf5, 0xf6, 0xff}
	if px := tt1.Image().RGBAAt(230, belowY); px != canvasBG {
		t.Fatalf("unexpected trailing card fill below last history item at y=%d: got %v want canvas %v", belowY, px, canvasBG)
	}

	// Long list: at least 8 items fit simultaneously inside 460x680 without clipping.
	longCfg := t.TempDir()
	records := make([]session.TransferRecord, 10)
	for i := range records {
		records[i] = session.TransferRecord{
			ID: fmt.Sprintf("rec-%d", i), Direction: session.Receiving,
			Peer: wire.Peer{Name: "书房 Mac"}, Name: fmt.Sprintf("归档文件_%02d.zip", i+1),
			FileCount: 1, Total: uint64((i + 1) * 1024), Paths: []string{"f.zip"},
			Status: "success", Completed: base.Add(-time.Duration(i) * time.Minute),
		}
	}
	seedHistory(t, longCfg, records...)
	c2, tt2, stop2 := offlineHistory(t, longCfg, &fileShell{})
	defer stop2()
	waitText(t, c2, tt2, "归档文件_01.zip", "归档文件_08.zip")
	footer, ok := tt2.Find("保存目录")
	eighth, ok8 := tt2.Find("归档文件_08.zip")
	if !ok || !ok8 || eighth.Y+eighth.H >= footer.Y {
		t.Fatalf("8th history item not fully visible above footer: 8th=%v footer=%v", eighth, footer)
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
