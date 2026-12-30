package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"
)

type PathConfig struct {
	Iface             string
	PeerPubKey        string
	DirectEndpoint    string
	RelayEndpoint     string
	PeerSyncURL       string
	ProbeInterval     time.Duration
	ProbeTimeout      time.Duration
	FailoverThreshold int
	FailbackInterval  time.Duration
}

type PathStatus struct {
	Enabled          bool      `json:"enabled"`
	Mode             string    `json:"mode"`
	Auto             bool      `json:"auto"`
	Iface            string    `json:"iface"`
	PeerPubKey       string    `json:"peer_pubkey"`
	DirectEndpoint   string    `json:"direct_endpoint"`
	RelayEndpoint    string    `json:"relay_endpoint"`
	ActiveEndpoint   string    `json:"active_endpoint"`
	HandshakeAgeSec  int64     `json:"handshake_age_sec"`
	RxBytes          uint64    `json:"rx_bytes"`
	TxBytes          uint64    `json:"tx_bytes"`
	LastRTTMs        float64   `json:"last_rtt_ms"`
	DirectRTTMs      float64   `json:"direct_rtt_ms"`
	RelayRTTMs       float64   `json:"relay_rtt_ms"`
	ConsecutiveFails int       `json:"consecutive_fails"`
	FailoverCount    int       `json:"failover_count"`
	FailbackCount    int       `json:"failback_count"`
	LastProbeOK      time.Time `json:"last_probe_ok,omitempty"`
	LastSwitchAt     time.Time `json:"last_switch_at,omitempty"`
	LastSwitchReason string    `json:"last_switch_reason,omitempty"`
}

type PathController struct {
	cfg   PathConfig
	httpc *http.Client

	mu                  sync.Mutex
	mode                string // "direct" or "relay"
	auto                bool
	lastRTTMs           float64
	directRTTMs         float64
	relayRTTMs          float64
	consecutiveFails    int
	failoverCount       int
	failbackCount       int
	lastProbeOK         time.Time
	lastSwitchAt        time.Time
	lastSwitchReason    string
	lastFailbackAttempt time.Time
}

func NewPathController(cfg PathConfig) *PathController {
	if cfg.Iface == "" {
		cfg.Iface = "wg0"
	}
	if cfg.ProbeInterval <= 0 {
		cfg.ProbeInterval = 500 * time.Millisecond
	}
	if cfg.ProbeTimeout <= 0 {
		cfg.ProbeTimeout = 450 * time.Millisecond
	}
	if cfg.FailoverThreshold <= 0 {
		cfg.FailoverThreshold = 4
	}
	if cfg.FailbackInterval <= 0 {
		cfg.FailbackInterval = 10 * time.Second
	}
	cfg.PeerSyncURL = strings.TrimRight(cfg.PeerSyncURL, "/")

	tr := &http.Transport{
		MaxIdleConns:        4,
		MaxIdleConnsPerHost: 4,
		IdleConnTimeout:     30 * time.Second,
	}
	return &PathController{
		cfg:   cfg,
		httpc: &http.Client{Timeout: cfg.ProbeTimeout, Transport: tr},
		mode:  "direct",
		auto:  true,
	}
}

func (p *PathController) Enabled() bool {
	return p != nil && p.cfg.PeerPubKey != "" && p.cfg.DirectEndpoint != "" && p.cfg.RelayEndpoint != "" && p.cfg.PeerSyncURL != ""
}

func (p *PathController) probeOnce(ctx context.Context) (float64, error) {
	reqCtx, cancel := context.WithTimeout(ctx, p.cfg.ProbeTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, p.cfg.PeerSyncURL+"/ping", nil)
	if err != nil {
		return 0, err
	}
	t0 := time.Now()
	resp, err := p.httpc.Do(req)
	if err != nil {
		return 0, err
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return 0, fmt.Errorf("ping status %d", resp.StatusCode)
	}
	return float64(time.Since(t0).Microseconds()) / 1000.0, nil
}

func (p *PathController) setEndpoint(ep string) error {
	cmd := exec.Command("wg", "set", p.cfg.Iface, "peer", p.cfg.PeerPubKey, "endpoint", ep)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("wg set endpoint %s: %v (%s)", ep, err, strings.TrimSpace(string(out)))
	}
	return nil
}

type wgPeerDump struct {
	endpoint        string
	handshakeAgeSec int64
	rxBytes         uint64
	txBytes         uint64
}

func (p *PathController) wgDumpPeer() wgPeerDump {
	out, err := exec.Command("wg", "show", p.cfg.Iface, "dump").Output()
	if err != nil {
		return wgPeerDump{handshakeAgeSec: -1}
	}
	now := time.Now().Unix()
	for _, line := range strings.Split(string(out), "\n") {
		cols := strings.Split(line, "\t")
		if len(cols) >= 7 && cols[0] == p.cfg.PeerPubKey {
			d := wgPeerDump{
				endpoint:        cols[2],
				handshakeAgeSec: -1,
			}
			if hs, err := strconv.ParseInt(cols[4], 10, 64); err == nil && hs > 0 {
				d.handshakeAgeSec = now - hs
				if d.handshakeAgeSec < 0 {
					d.handshakeAgeSec = 0
				}
			}
			d.rxBytes, _ = strconv.ParseUint(cols[5], 10, 64)
			d.txBytes, _ = strconv.ParseUint(cols[6], 10, 64)
			return d
		}
	}
	return wgPeerDump{handshakeAgeSec: -1}
}

func (p *PathController) Status() PathStatus {
	if !p.Enabled() {
		return PathStatus{Enabled: false}
	}
	dump := p.wgDumpPeer()
	p.mu.Lock()
	defer p.mu.Unlock()
	return PathStatus{
		Enabled:          true,
		Mode:             p.mode,
		Auto:             p.auto,
		Iface:            p.cfg.Iface,
		PeerPubKey:       p.cfg.PeerPubKey,
		DirectEndpoint:   p.cfg.DirectEndpoint,
		RelayEndpoint:    p.cfg.RelayEndpoint,
		ActiveEndpoint:   dump.endpoint,
		HandshakeAgeSec:  dump.handshakeAgeSec,
		RxBytes:          dump.rxBytes,
		TxBytes:          dump.txBytes,
		LastRTTMs:        p.lastRTTMs,
		DirectRTTMs:      p.directRTTMs,
		RelayRTTMs:       p.relayRTTMs,
		ConsecutiveFails: p.consecutiveFails,
		FailoverCount:    p.failoverCount,
		FailbackCount:    p.failbackCount,
		LastProbeOK:      p.lastProbeOK,
		LastSwitchAt:     p.lastSwitchAt,
		LastSwitchReason: p.lastSwitchReason,
	}
}

func (p *PathController) SwitchManual(ctx context.Context, mode string) (PathStatus, error) {
	if !p.Enabled() {
		return PathStatus{}, fmt.Errorf("path controller not enabled")
	}
	p.mu.Lock()
	switch mode {
	case "direct":
		if err := p.setEndpoint(p.cfg.DirectEndpoint); err != nil {
			p.mu.Unlock()
			return PathStatus{}, err
		}
		p.mode = "direct"
		p.auto = false
		p.consecutiveFails = 0
		p.lastSwitchAt = time.Now()
		p.lastSwitchReason = "manual direct"
		log.Printf("[path] manual switch -> direct (%s)", p.cfg.DirectEndpoint)
	case "relay":
		if err := p.setEndpoint(p.cfg.RelayEndpoint); err != nil {
			p.mu.Unlock()
			return PathStatus{}, err
		}
		p.mode = "relay"
		p.auto = false
		p.consecutiveFails = 0
		p.lastSwitchAt = time.Now()
		p.lastSwitchReason = "manual relay"
		log.Printf("[path] manual switch -> relay (%s)", p.cfg.RelayEndpoint)
	case "auto":
		p.auto = true
		p.consecutiveFails = 0
		p.lastFailbackAttempt = time.Now()
		log.Printf("[path] automatic failover/failback re-enabled (mode=%s)", p.mode)
	default:
		p.mu.Unlock()
		return PathStatus{}, fmt.Errorf("unknown mode %q (want direct|relay|auto)", mode)
	}
	p.mu.Unlock()

	// Fire a probe immediately so responder roams right away
	if mode == "direct" || mode == "relay" {
		_, _ = p.probeOnce(ctx)
	}
	return p.Status(), nil
}

func (p *PathController) Run(ctx context.Context) {
	if !p.Enabled() {
		return
	}
	log.Printf("[path] controller active: iface=%s direct=%s relay=%s probe=%s/%s failover=%d failback=%s",
		p.cfg.Iface, p.cfg.DirectEndpoint, p.cfg.RelayEndpoint,
		p.cfg.ProbeInterval, p.cfg.ProbeTimeout, p.cfg.FailoverThreshold, p.cfg.FailbackInterval)

	ticker := time.NewTicker(p.cfg.ProbeInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			p.step(ctx)
		}
	}
}

func (p *PathController) step(ctx context.Context) {
	rtt, err := p.probeOnce(ctx)
	now := time.Now()

	p.mu.Lock()
	if err == nil {
		p.consecutiveFails = 0
		p.lastRTTMs = rtt
		p.lastProbeOK = now
		if p.mode == "direct" {
			p.directRTTMs = rtt
		} else {
			p.relayRTTMs = rtt
		}
		needFailbackProbe := p.auto && p.mode == "relay" && now.Sub(p.lastFailbackAttempt) >= p.cfg.FailbackInterval
		if !needFailbackProbe {
			p.mu.Unlock()
			return
		}
		// Attempt failback to direct
		p.lastFailbackAttempt = now
		log.Printf("[path] probing direct endpoint %s for failback...", p.cfg.DirectEndpoint)
		if setErr := p.setEndpoint(p.cfg.DirectEndpoint); setErr != nil {
			log.Printf("[path] failback setEndpoint error: %v", setErr)
			p.mu.Unlock()
			return
		}
		p.mu.Unlock()

		// Test up to 2 probes on direct
		var okRTT float64
		directOK := false
		for i := 0; i < 2; i++ {
			if r, perr := p.probeOnce(ctx); perr == nil {
				okRTT = r
				directOK = true
				break
			}
			time.Sleep(100 * time.Millisecond)
		}

		p.mu.Lock()
		if directOK {
			// Verify kernel WG did not roam back to relay due to an in-flight packet from responder
			if d := p.wgDumpPeer(); d.endpoint != p.cfg.DirectEndpoint {
				_ = p.setEndpoint(p.cfg.DirectEndpoint)
				_, _ = p.probeOnce(ctx)
			}
			if d := p.wgDumpPeer(); d.endpoint != p.cfg.DirectEndpoint {
				// Still saw relay packet; do not claim failback yet
				log.Printf("[path] failback probe replied via %s instead of direct %s; staying on relay", d.endpoint, p.cfg.DirectEndpoint)
				_ = p.setEndpoint(p.cfg.RelayEndpoint)
				p.mu.Unlock()
				return
			}
			p.mode = "direct"
			p.failbackCount++
			p.consecutiveFails = 0
			p.lastRTTMs = okRTT
			p.directRTTMs = okRTT
			p.lastProbeOK = time.Now()
			p.lastSwitchAt = time.Now()
			p.lastSwitchReason = fmt.Sprintf("auto failback (rtt=%.2fms)", okRTT)
			log.Printf("[path] FAILBACK succeeded -> direct %s (rtt=%.2fms)", p.cfg.DirectEndpoint, okRTT)
			p.mu.Unlock()
			return
		}
		// Direct still unreachable: revert immediately to relay
		if setErr := p.setEndpoint(p.cfg.RelayEndpoint); setErr != nil {
			log.Printf("[path] revert to relay error: %v", setErr)
		} else {
			log.Printf("[path] direct %s still unreachable; staying on relay %s", p.cfg.DirectEndpoint, p.cfg.RelayEndpoint)
		}
		p.mu.Unlock()
		// Trigger responder roam back to relay immediately
		_, _ = p.probeOnce(ctx)
		return
	}

	// Probe failed
	p.consecutiveFails++
	fails := p.consecutiveFails
	if p.auto && p.mode == "direct" && fails >= p.cfg.FailoverThreshold {
		log.Printf("[path] FAILOVER triggered: %d consecutive probe failures (%v); switching %s -> relay %s",
			fails, err, p.cfg.DirectEndpoint, p.cfg.RelayEndpoint)
		if setErr := p.setEndpoint(p.cfg.RelayEndpoint); setErr != nil {
			log.Printf("[path] failover setEndpoint error: %v", setErr)
			p.mu.Unlock()
			return
		}
		p.mode = "relay"
		p.failoverCount++
		p.consecutiveFails = 0
		p.lastSwitchAt = time.Now()
		p.lastFailbackAttempt = time.Now()
		p.lastSwitchReason = fmt.Sprintf("auto failover (%d missed probes)", fails)
		p.mu.Unlock()

		// Fire an immediate probe over wg0 so WireGuard sends a packet through the relay
		// and the responder roams to the relay immediately.
		t0 := time.Now()
		if rttRelay, rerr := p.probeOnce(ctx); rerr == nil {
			p.mu.Lock()
			p.lastRTTMs = rttRelay
			p.relayRTTMs = rttRelay
			p.lastProbeOK = time.Now()
			p.mu.Unlock()
			log.Printf("[path] relay active %s (roam+rtt=%.2fms, total=%.2fms)",
				p.cfg.RelayEndpoint, rttRelay, float64(time.Since(t0).Microseconds())/1000.0)
		} else {
			log.Printf("[path] immediate post-failover probe error (will retry next tick): %v", rerr)
		}
		return
	}
	p.mu.Unlock()
}

func (p *PathController) RegisterRoutes(mux *http.ServeMux) {
	mux.HandleFunc("/path", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(p.Status())
	})
	mux.HandleFunc("/path/switch", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		mode := r.URL.Query().Get("mode")
		st, err := p.SwitchManual(r.Context(), mode)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(st)
	})
}
