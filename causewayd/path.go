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
	Hub               *EventHub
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

type WgPeerInfo struct {
	PubKey          string `json:"pubkey"`
	Endpoint        string `json:"endpoint"`
	AllowedIPs      string `json:"allowed_ips"`
	HandshakeAgeSec int64  `json:"handshake_age_sec"`
	RxBytes         uint64 `json:"rx_bytes"`
	TxBytes         uint64 `json:"tx_bytes"`
	Keepalive       string `json:"keepalive"`
}

type WgInfo struct {
	Iface      string       `json:"iface"`
	PubKey     string       `json:"pubkey"`
	ListenPort int          `json:"listen_port"`
	Peers      []WgPeerInfo `json:"peers"`
}

func WgDumpAll(iface string) WgInfo {
	if iface == "" {
		iface = "wg0"
	}
	info := WgInfo{Iface: iface}
	out, err := exec.Command("wg", "show", iface, "dump").Output()
	if err != nil {
		return info
	}
	now := time.Now().Unix()
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	for i, line := range lines {
		if line == "" {
			continue
		}
		cols := strings.Split(line, "\t")
		if i == 0 && len(cols) >= 3 {
			info.PubKey = cols[1]
			info.ListenPort, _ = strconv.Atoi(cols[2])
			continue
		}
		if len(cols) >= 8 {
			p := WgPeerInfo{
				PubKey:          cols[0],
				Endpoint:        cols[2],
				AllowedIPs:      cols[3],
				HandshakeAgeSec: -1,
				Keepalive:       cols[7],
			}
			if hs, err := strconv.ParseInt(cols[4], 10, 64); err == nil && hs > 0 {
				p.HandshakeAgeSec = now - hs
				if p.HandshakeAgeSec < 0 {
					p.HandshakeAgeSec = 0
				}
			}
			p.RxBytes, _ = strconv.ParseUint(cols[5], 10, 64)
			p.TxBytes, _ = strconv.ParseUint(cols[6], 10, 64)
			info.Peers = append(info.Peers, p)
		}
	}
	return info
}

type PathController struct {
	cfg   PathConfig
	tr    *http.Transport
	httpc *http.Client

	mu                  sync.Mutex
	mode                string // "direct" or "relay"
	auto                bool
	lastRTTMs           float64
	directRTTMs         float64
	relayRTTMs          float64
	consecutiveFails    int
	firstFailAt         time.Time
	failoverCount       int
	failbackCount       int
	lastProbeOK         time.Time
	lastSwitchAt        time.Time
	lastSwitchReason    string
	lastFailbackAttempt time.Time
	failbackBackoff     time.Duration
}

func NewPathController(cfg PathConfig) *PathController {
	if cfg.Iface == "" {
		cfg.Iface = "wg0"
	}
	if cfg.ProbeInterval <= 0 {
		cfg.ProbeInterval = 150 * time.Millisecond
	}
	if cfg.ProbeTimeout <= 0 {
		cfg.ProbeTimeout = 100 * time.Millisecond
	}
	if cfg.FailoverThreshold <= 0 {
		cfg.FailoverThreshold = 3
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
		cfg:             cfg,
		tr:              tr,
		httpc:           &http.Client{Timeout: cfg.ProbeTimeout, Transport: tr},
		mode:            "direct",
		auto:            true,
		failbackBackoff: cfg.FailbackInterval,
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

// burstRoam drops stale pooled connections and fires a small burst of fresh HTTP probes
// over wg0 immediately after an endpoint change so WireGuard emits packets on the new
// endpoint and the responder roams within 1 RTT.
func (p *PathController) burstRoam(ctx context.Context) (float64, error) {
	p.tr.CloseIdleConnections()
	var bestRTT float64
	var lastErr error
	ok := false
	type res struct {
		rtt float64
		err error
	}
	ch := make(chan res, 3)
	for i := 0; i < 3; i++ {
		go func(delay time.Duration) {
			if delay > 0 {
				time.Sleep(delay)
			}
			// Use a fresh non-keepalive transport for the roam burst so every probe
			// sends a TCP SYN over wg0 immediately.
			c := &http.Client{
				Timeout: p.cfg.ProbeTimeout,
				Transport: &http.Transport{
					DisableKeepAlives: true,
				},
			}
			reqCtx, cancel := context.WithTimeout(ctx, p.cfg.ProbeTimeout)
			defer cancel()
			req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, p.cfg.PeerSyncURL+"/ping", nil)
			if err != nil {
				ch <- res{err: err}
				return
			}
			t0 := time.Now()
			resp, err := c.Do(req)
			if err != nil {
				ch <- res{err: err}
				return
			}
			_, _ = io.Copy(io.Discard, resp.Body)
			resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				ch <- res{err: fmt.Errorf("ping status %d", resp.StatusCode)}
				return
			}
			ch <- res{rtt: float64(time.Since(t0).Microseconds()) / 1000.0}
		}(time.Duration(i) * 8 * time.Millisecond)
	}
	for i := 0; i < 3; i++ {
		r := <-ch
		if r.err == nil {
			if !ok || r.rtt < bestRTT {
				bestRTT = r.rtt
			}
			ok = true
		} else {
			lastErr = r.err
		}
	}
	if ok {
		return bestRTT, nil
	}
	return 0, lastErr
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
	info := WgDumpAll(p.cfg.Iface)
	for _, peer := range info.Peers {
		if peer.PubKey == p.cfg.PeerPubKey {
			return wgPeerDump{
				endpoint:        peer.Endpoint,
				handshakeAgeSec: peer.HandshakeAgeSec,
				rxBytes:         peer.RxBytes,
				txBytes:         peer.TxBytes,
			}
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
		p.failbackBackoff = p.cfg.FailbackInterval
		p.lastSwitchAt = time.Now()
		p.lastSwitchReason = "manual direct"
		log.Printf("[path] manual switch -> direct (%s)", p.cfg.DirectEndpoint)
		if p.cfg.Hub != nil {
			p.cfg.Hub.PublishLocal("path_manual", "manual switch -> direct", p.cfg.DirectEndpoint, 0, map[string]any{"mode": "direct", "endpoint": p.cfg.DirectEndpoint})
		}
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
		if p.cfg.Hub != nil {
			p.cfg.Hub.PublishLocal("path_manual", "manual switch -> relay", p.cfg.RelayEndpoint, 0, map[string]any{"mode": "relay", "endpoint": p.cfg.RelayEndpoint})
		}
	case "auto":
		p.auto = true
		p.consecutiveFails = 0
		p.failbackBackoff = p.cfg.FailbackInterval
		p.lastFailbackAttempt = time.Now()
		log.Printf("[path] automatic failover/failback re-enabled (mode=%s)", p.mode)
	default:
		p.mu.Unlock()
		return PathStatus{}, fmt.Errorf("unknown mode %q (want direct|relay|auto)", mode)
	}
	p.mu.Unlock()

	if mode == "direct" || mode == "relay" {
		_, _ = p.burstRoam(ctx)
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
	if dump := p.wgDumpPeer(); dump.endpoint != "" && dump.endpoint != p.cfg.DirectEndpoint {
		if err := p.setEndpoint(p.cfg.DirectEndpoint); err == nil {
			_, _ = p.burstRoam(ctx)
		}
	}

	timer := time.NewTimer(p.cfg.ProbeInterval)
	defer timer.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
			fastRetry := p.step(ctx)
			nextWait := p.cfg.ProbeInterval
			if fastRetry {
				nextWait = 15 * time.Millisecond
			}
			timer.Reset(nextWait)
		}
	}
}

// step runs one probe cycle and returns true if we saw a miss and should fast-reprobe.
func (p *PathController) step(ctx context.Context) bool {
	rtt, err := p.probeOnce(ctx)
	now := time.Now()

	p.mu.Lock()
	if err == nil {
		p.consecutiveFails = 0
		p.firstFailAt = time.Time{}
		p.lastRTTMs = rtt
		p.lastProbeOK = now
		if p.mode == "direct" {
			p.directRTTMs = rtt
		} else {
			p.relayRTTMs = rtt
		}
		needFailbackProbe := p.auto && p.mode == "relay" && now.Sub(p.lastFailbackAttempt) >= p.failbackBackoff
		if !needFailbackProbe {
			p.mu.Unlock()
			return false
		}
		// Attempt failback to direct (requires 2 consecutive successes to prevent flapping)
		p.lastFailbackAttempt = now
		log.Printf("[path] probing direct endpoint %s for failback...", p.cfg.DirectEndpoint)
		if setErr := p.setEndpoint(p.cfg.DirectEndpoint); setErr != nil {
			log.Printf("[path] failback setEndpoint error: %v", setErr)
			p.mu.Unlock()
			return false
		}
		p.mu.Unlock()

		p.tr.CloseIdleConnections()
		var okRTT float64
		okCount := 0
		for i := 0; i < 2; i++ {
			r, perr := p.probeOnce(ctx)
			if perr != nil {
				break
			}
			okRTT = r
			okCount++
		}

		p.mu.Lock()
		if okCount == 2 {
			p.mode = "direct"
			p.directRTTMs = okRTT
			p.lastRTTMs = okRTT
			p.failbackCount++
			p.consecutiveFails = 0
			p.failbackBackoff = p.cfg.FailbackInterval
			p.lastSwitchAt = time.Now()
			p.lastSwitchReason = fmt.Sprintf("auto failback (rtt=%.2fms)", okRTT)
			fbCount := p.failbackCount
			p.mu.Unlock()
			log.Printf("[path] FAILBACK succeeded -> direct %s (rtt=%.2fms)", p.cfg.DirectEndpoint, okRTT)
			if p.cfg.Hub != nil {
				p.cfg.Hub.PublishLocal("failback", "auto failback -> direct", fmt.Sprintf("%s (rtt %.2f ms)", p.cfg.DirectEndpoint, okRTT), okRTT, map[string]any{
					"mode":           "direct",
					"endpoint":       p.cfg.DirectEndpoint,
					"rtt_ms":         okRTT,
					"failback_count": fbCount,
				})
			}
			return false
		}
		// Direct still down: revert immediately to relay, increase backoff (hysteresis), and roam back
		_ = p.setEndpoint(p.cfg.RelayEndpoint)
		p.failbackBackoff *= 2
		if p.failbackBackoff > 30*time.Second {
			p.failbackBackoff = 30 * time.Second
		}
		nextBackoff := p.failbackBackoff
		p.mu.Unlock()
		_, _ = p.burstRoam(ctx)
		log.Printf("[path] direct still unreachable (%d/2 probes); staying on relay %s (next probe in %s)",
			okCount, p.cfg.RelayEndpoint, nextBackoff)
		return false
	}

	// Probe failed
	if p.consecutiveFails == 0 {
		p.firstFailAt = now
	}
	p.consecutiveFails++
	fails := p.consecutiveFails
	if p.auto && p.mode == "direct" && fails >= p.cfg.FailoverThreshold {
		log.Printf("[path] FAILOVER triggered: %d consecutive probe failures (%v); switching %s -> relay %s",
			fails, err, p.cfg.DirectEndpoint, p.cfg.RelayEndpoint)
		if setErr := p.setEndpoint(p.cfg.RelayEndpoint); setErr != nil {
			log.Printf("[path] failover setEndpoint error: %v", setErr)
			p.mu.Unlock()
			return false
		}
		p.mode = "relay"
		p.failoverCount++
		p.consecutiveFails = 0
		p.failbackBackoff = p.cfg.FailbackInterval
		p.lastSwitchAt = time.Now()
		p.lastFailbackAttempt = time.Now()
		detectMs := float64(time.Since(p.firstFailAt).Microseconds()) / 1000.0
		if p.firstFailAt.IsZero() {
			detectMs = float64(fails) * float64(p.cfg.ProbeTimeout.Milliseconds())
		}
		p.firstFailAt = time.Time{}
		foCount := p.failoverCount
		p.lastSwitchReason = fmt.Sprintf("auto failover (%d missed probes, %.0fms)", fails, detectMs)
		p.mu.Unlock()

		// Fire an immediate burst over wg0 so WireGuard transmits through the relay
		// and the responder roams to the relay within 1 RTT.
		t0 := time.Now()
		if rttRelay, rerr := p.burstRoam(ctx); rerr == nil {
			roamMs := float64(time.Since(t0).Microseconds()) / 1000.0
			p.mu.Lock()
			p.lastRTTMs = rttRelay
			p.relayRTTMs = rttRelay
			p.lastProbeOK = time.Now()
			p.mu.Unlock()
			log.Printf("[path] relay active %s (roam+rtt=%.2fms, total=%.2fms)",
				p.cfg.RelayEndpoint, rttRelay, roamMs)
			if p.cfg.Hub != nil {
				p.cfg.Hub.PublishLocal("failover", "auto failover -> blind relay",
					fmt.Sprintf("detected in %.0f ms · %s (rtt %.2f ms)", detectMs, p.cfg.RelayEndpoint, rttRelay),
					detectMs,
					map[string]any{
						"mode":           "relay",
						"endpoint":       p.cfg.RelayEndpoint,
						"detect_ms":      detectMs,
						"roam_ms":        roamMs,
						"rtt_ms":         rttRelay,
						"failover_count": foCount,
					})
			}
		} else {
			log.Printf("[path] immediate post-failover roam burst error (will retry): %v", rerr)
			if p.cfg.Hub != nil {
				p.cfg.Hub.PublishLocal("failover", "auto failover -> blind relay",
					fmt.Sprintf("detected in %.0f ms · %s", detectMs, p.cfg.RelayEndpoint),
					detectMs,
					map[string]any{
						"mode":           "relay",
						"endpoint":       p.cfg.RelayEndpoint,
						"detect_ms":      detectMs,
						"failover_count": foCount,
					})
			}
		}
		return false
	}
	shouldFastRetry := p.auto && p.mode == "direct" && fails > 0 && fails < p.cfg.FailoverThreshold
	p.mu.Unlock()
	if shouldFastRetry {
		p.tr.CloseIdleConnections()
	}
	return shouldFastRetry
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
