package wire

import (
	"encoding/binary"
	"unicode"
	"unicode/utf8"
)

type LogLevel byte

const (
	LevelOff LogLevel = iota
	LevelError
	LevelWarn
	LevelInfo
	LevelDebug
)

func (level LogLevel) String() string {
	if level > LevelDebug {
		return "未知"
	}
	return [...]string{"OFF", "ERROR", "WARN", "INFO", "DEBUG"}[level]
}

type LogModule byte

const ModuleUSB LogModule = 5

func (m LogModule) String() string {
	if m > 5 {
		return "未知"
	}
	return [...]string{"SYS", "AWDL", "MDNS", "AIRDROP", "BLE", "USB"}[m]
}

type LogEntry struct {
	// Sequence is assigned by the host to identify rows across ring-buffer wraparound.
	Sequence uint64
	Level    LogLevel
	Module   LogModule
	UptimeMS uint32
	Text     string
}

func ParseLog(p []byte) (LogEntry, error) {
	if len(p) < 8 || len(p) > 264 || p[0] < 1 || p[0] > 4 || p[1] > 5 ||
		int(binary.LittleEndian.Uint16(p[6:8])) != len(p)-8 || !utf8.Valid(p[8:]) {
		return LogEntry{}, errPayload
	}
	msg := string(p[8:])
	for _, r := range msg {
		if unicode.IsControl(r) {
			return LogEntry{}, errPayload
		}
	}
	return LogEntry{Level: LogLevel(p[0]), Module: LogModule(p[1]), UptimeMS: binary.LittleEndian.Uint32(p[2:6]), Text: msg}, nil
}
