package desktop_test

import (
	"testing"

	"github.com/Curtion/esp32-airdrop/pc/internal/desktop"
	"github.com/Curtion/esp32-airdrop/pc/internal/session"
	"github.com/Curtion/esp32-airdrop/pc/internal/simulator"
	"github.com/egoist/mygo/ui"
)

func TestHardwareStripOpensDiagnosticsWithBridgeUnplugged(t *testing.T) {
	controller := session.New(simulator.New(), t.TempDir())
	screen := desktop.New(controller)
	opened := false
	screen.OpenDiagnostics = func() { opened = true }
	tt := ui.NewTester(screen.View, 460, 680)
	if err := tt.Click("诊断"); err != nil {
		t.Fatal(err)
	}
	if !opened {
		t.Fatal("diagnostic window was not opened")
	}
}
