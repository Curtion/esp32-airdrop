package session

import (
	"context"
	"sort"
	"time"

	"github.com/Curtion/esp32-airdrop/pc/internal/serial"
)

const probeTimeout = 800 * time.Millisecond
const commandTimeout = 3 * time.Second

type candidate struct {
	Bridge
	err error
}

type discovery struct {
	list []candidate
	err  error
}

// Probe only new candidates while connected; an already bound physical port
// must never be reopened during background enumeration.
func find(ctx context.Context, traffic *traffic, ports serial.Transport, known []Bridge) discovery {
	endpoints, err := ports.List()
	if ctx.Err() != nil {
		return discovery{err: ctx.Err()}
	}
	if err != nil {
		return discovery{err: err}
	}
	results := make(chan candidate, len(endpoints))
	for _, p := range endpoints {
		found := false
		for _, b := range known {
			if b.Port == p {
				results <- candidate{Bridge: b}
				found = true
				break
			}
		}
		if !found {
			go func() {
				probeCtx, cancel := context.WithTimeout(ctx, probeTimeout)
				defer cancel()
				l, info, err := handshake(probeCtx, traffic, ports, p, false)
				if l != nil {
					l.close()
				}
				results <- candidate{Bridge: Bridge{Port: p, Name: info.Name}, err: err}
			}()
		}
	}
	var d discovery
	for range endpoints {
		select {
		case result := <-results:
			d.list = append(d.list, result)
		case <-ctx.Done():
			d.err = ctx.Err()
			return d
		}
	}
	sort.Slice(d.list, func(i, j int) bool { return d.list[i].Port.Name < d.list[j].Port.Name })
	return d
}
