package serial

import "testing"

func TestUSBInstanceSelector(t *testing.T) {
	for _, tc := range []struct {
		id       string
		selected bool
	}{
		{`USB\VID_303A&PID_1001&MI_00\9&123&0&0000`, true},
		{`usb\vid_303a&pid_1001\10:BD:A3:DC:62:FC`, true},
		{`USB\VID_043E&PID_9A39&MI_01\something`, false},
		{`USB\VID_303A&PID_10010\serial`, false},
		{`ROOT\VID_303A&PID_1001\serial`, false},
	} {
		if got := isBridgeInstance(tc.id); got != tc.selected {
			t.Errorf("isBridgeInstance(%q) = %v", tc.id, got)
		}
	}
}
