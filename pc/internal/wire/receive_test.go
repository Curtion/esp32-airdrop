package wire

import (
	"bytes"
	"strings"
	"testing"
)

func TestReceiveAuthorizationPayloads(t *testing.T) {
	ask := ReceiveAsk{MAC: [6]byte{1, 2, 3, 4, 5, 6}, FileCount: 2, Total: 0x0102030405, Sender: "Mac", Name: "图"}
	golden := fromHex(t, "01020304050602000504030201000000034d616303e59bbe")
	data, err := ask.Payload()
	if err != nil || !bytes.Equal(data, golden) || RecvAsk != 0x25 || RecvAskReply != 0x26 {
		t.Fatalf("ASK = %x, %v", data, err)
	}
	if got, err := ParseReceiveAsk(golden); err != nil || got != ask {
		t.Fatalf("decoded ASK = %+v, %v", got, err)
	}
	for _, p := range [][]byte{golden[:16], golden[:len(golden)-1], append(bytes.Clone(golden), 0), append(bytes.Clone(golden[:16]), 1, 255, 0), append(bytes.Clone(golden[:16]), 81)} {
		if _, err := ParseReceiveAsk(p); err == nil {
			t.Fatalf("accepted malformed ASK %x", p)
		}
	}
	for _, ask := range []ReceiveAsk{{}, {Sender: strings.Repeat("a", 80), Name: strings.Repeat("图", 85)}} {
		p, err := ask.Payload()
		if err != nil {
			t.Fatal(err)
		}
		if got, err := ParseReceiveAsk(p); err != nil || got != ask {
			t.Fatalf("ASK boundary: %+v, %v", got, err)
		}
	}
	for _, ask := range []ReceiveAsk{{Sender: strings.Repeat("a", 81)}, {Name: strings.Repeat("a", 256)}, {Sender: "\xff"}} {
		if _, err := ask.Payload(); err == nil {
			t.Fatal("encoded invalid ASK")
		}
	}
	for i, decision := range []bool{false, true} {
		p := ReceiveDecisionPayload(decision)
		got, err := ParseReceiveDecision([]byte{byte(i)})
		if !bytes.Equal(p, []byte{byte(i)}) || got != decision || err != nil {
			t.Fatalf("decision %v = %x, %v, %v", decision, p, got, err)
		}
	}
	for _, p := range [][]byte{nil, {0, 1}, {2}, {1, 0}, {1, 4}} {
		if _, err := ParseReceiveDecision(p); err == nil {
			t.Fatalf("accepted decision %x", p)
		}
	}
}

func TestReceiveCreditPayload(t *testing.T) {
	if p := ReceiveCreditPayload(0x12345678); RecvCredit != 0x27 || !bytes.Equal(p, []byte{0x78, 0x56, 0x34, 0x12}) {
		t.Fatalf("credit = %x", p)
	}
}
