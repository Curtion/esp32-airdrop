package wire

import "fmt"

const (
	LegacyAirDrop byte = 1 << iota
	Prepair
)

type Peer struct {
	MAC   [6]byte
	RSSI  int8
	Flags byte
	Name  string
}

func (p Peer) DisplayName() string {
	if p.Name != "" {
		return p.Name
	}
	return fmt.Sprintf("未命名苹果设备 (%02X:%02X)", p.MAC[4], p.MAC[5])
}

func ParsePeerList(p []byte) ([]Peer, error) {
	if len(p) == 0 || p[0] > 16 {
		return nil, errPayload
	}
	n := int(p[0])
	peers := make([]Peer, 0, n)
	p = p[1:]
	for range n {
		if len(p) < 9 {
			return nil, errPayload
		}
		name, tail, err := readText(p[8:], 80)
		if err != nil {
			return nil, err
		}
		peers = append(peers, Peer{MAC: [6]byte(p[:6]), RSSI: int8(p[6]), Flags: p[7], Name: name})
		p = tail
	}
	if len(p) != 0 {
		return nil, errPayload
	}
	return peers, nil
}
