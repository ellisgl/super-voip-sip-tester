package main

import (
	"context"
	"fmt"
	"time"
)

// Phase 0 check 1: REGISTER over every transport on both PBXs (compare: make -C lab smoke).
func cmdRegister(o opts) int {
	exts := map[string]string{"udp": "1001", "tcp": "1002", "tls": "2001", "ws": "3001", "wss": "3002"}
	failed, total := 0, 0
	for _, pbx := range o.pbxList() {
		for _, t := range o.transportList() {
			total++
			start := time.Now()
			err := func() error {
				p, err := newPhone(phoneConfig{PBX: pbx, Transport: t, Ext: exts[t], Host: o.host, CAFile: o.ca, Log: o.logger()})
				if err != nil {
					return err
				}
				defer p.close()
				ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
				defer cancel()
				if err := p.serve(ctx, nil); err != nil {
					return fmt.Errorf("serve: %w", err)
				}
				return p.register(ctx)
			}()
			status := "PASS"
			detail := "registered"
			if err != nil {
				failed++
				status, detail = "FAIL", err.Error()
			}
			fmt.Printf("%s  %-10s %-3s ext %s  %5.2fs  %s\n", status, pbx, t, exts[t], time.Since(start).Seconds(), detail)
		}
	}
	return summary(total, failed)
}
