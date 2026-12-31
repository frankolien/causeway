package main

import (
	"context"
	"embed"
	"encoding/json"
	"fmt"
	"io/fs"
	"log"
	"net"
	"net/http"
	"os"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"
)

//go:embed ui/*
var uiFiles embed.FS

type VMEntry struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	IP      string `json:"ip"`
	FQDN    string `json:"fqdn,omitempty"`
	Linked  bool   `json:"linked"`
	Phase   string `json:"phase"`
	Cluster string `json:"cluster"`
}

type ClusterSnapshot struct {
	Cluster      string           `json:"cluster"`
	Label        string           `json:"label"`
	Arch         string           `json:"arch"`
	Cloud        string           `json:"cloud"`
	Subnet       string           `json:"subnet"`
	WgIP         string           `json:"wg_ip"`
	BehindNAT    bool             `json:"behind_nat"`
	Online       bool             `json:"online"`
	Machines     []VMEntry        `json:"machines"`
	WireGuard    WgInfo           `json:"wireguard"`
	Path         PathStatus       `json:"path"`
	NFT          NftCounters      `json:"nft"`
	RxBytesSec   float64          `json:"rx_bytes_sec"`
	TxBytesSec   float64          `json:"tx_bytes_sec"`
	ActiveMove   *MoveState       `json:"active_move,omitempty"`
	RecentEvents []DashboardEvent `json:"recent_events,omitempty"`
	UpdatedAt    string           `json:"updated_at"`
}

type TunnelSummary struct {
	Mode             string  `json:"mode"`
	Auto             bool    `json:"auto"`
	Controller       string  `json:"controller"`
	ActiveEndpoint   string  `json:"active_endpoint"`
	DirectEndpoint   string  `json:"direct_endpoint"`
	RelayEndpoint    string  `json:"relay_endpoint"`
	RTTMs            float64 `json:"rtt_ms"`
	DirectRTTMs      float64 `json:"direct_rtt_ms"`
	RelayRTTMs       float64 `json:"relay_rtt_ms"`
	HandshakeAgeSec  int64   `json:"handshake_age_sec"`
	RxBytes          uint64  `json:"rx_bytes"`
	TxBytes          uint64  `json:"tx_bytes"`
	RxMbps           float64 `json:"rx_mbps"`
	TxMbps           float64 `json:"tx_mbps"`
	FailoverCount    int     `json:"failover_count"`
	FailbackCount    int     `json:"failback_count"`
	LastSwitchReason string  `json:"last_switch_reason,omitempty"`
	LastSwitchAt     string  `json:"last_switch_at,omitempty"`
	MTU              int     `json:"mtu"`
}

type IsolationSummary struct {
	TotalBlockedPackets uint64 `json:"total_blocked_packets"`
	TotalBlockedBytes   uint64 `json:"total_blocked_bytes"`
	BlockedOutPackets   uint64 `json:"blocked_out_packets"`
	BlockedInPackets    uint64 `json:"blocked_in_packets"`
}

type DashboardState struct {
	GeneratedAt string            `json:"generated_at"`
	ServedBy    string            `json:"served_by"`
	Network     string            `json:"network"`
	Clusters    []ClusterSnapshot `json:"clusters"`
	Tunnel      TunnelSummary     `json:"tunnel"`
	Isolation   IsolationSummary  `json:"isolation"`
	Move        *MoveState        `json:"move,omitempty"`
	Events      []DashboardEvent  `json:"events"`
}

type DashboardConfig struct {
	Cluster     string
	PeerCluster string
	NetworkName string
	LinkedNetID string
	DNSListen   string
	SyncListen  string
	PeerSyncURL string
	WgIface     string
	Virtax      *VirtaxClient
	Store       *RecordStore
	PathCtrl    *PathController
	Hub         *EventHub
}

type DashboardServer struct {
	cfg   DashboardConfig
	httpc *http.Client

	mu          sync.RWMutex
	allLocalVMs []VMEntry
	lastWgRx    uint64
	lastWgTx    uint64
	lastWgAt    time.Time
	rxBytesSec  float64
	txBytesSec  float64
	lastNft     NftCounters
	hasLastNft  bool
	peerSnap    *ClusterSnapshot
	peerErr     string
	peerRTTMs   float64
}

func NewDashboardServer(cfg DashboardConfig) *DashboardServer {
	return &DashboardServer{
		cfg:   cfg,
		httpc: &http.Client{Timeout: 1500 * time.Millisecond},
	}
}

func clusterMeta(cluster string) (label, cloud, arch, subnet string, behindNAT bool) {
	switch strings.ToLower(cluster) {
	case "a":
		return "GCP Belgium (Intel)", "Google Cloud · europe-west1", detectCPUShort("Intel x86_64"), "10.64.0.0/10", false
	case "fra":
		return "boxd Frankfurt (AMD)", "boxd · fra-probe", detectCPUShort("AMD EPYC"), "172.20.0.0/14", true
	default:
		return "Cluster " + strings.ToUpper(cluster), "virtax", runtime.GOARCH, "", false
	}
}

func detectCPUShort(fallback string) string {
	b, err := os.ReadFile("/proc/cpuinfo")
	if err != nil {
		return fallback
	}
	s := string(b)
	if strings.Contains(s, "AMD") {
		return "AMD EPYC"
	}
	if strings.Contains(s, "Intel") {
		return "Intel Xeon"
	}
	return fallback
}

func hostFromAddr(addr string) string {
	h, _, err := net.SplitHostPort(addr)
	if err != nil {
		return addr
	}
	return h
}

func (d *DashboardServer) RefreshLocalMachines(ctx context.Context) {
	if d.cfg.Virtax == nil {
		return
	}
	rctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	machines, err := d.cfg.Virtax.ListMachines(rctx, "")
	if err != nil {
		return
	}
	out := make([]VMEntry, 0, len(machines))
	for _, m := range machines {
		entry := VMEntry{
			ID:      m.ID,
			Name:    m.Name,
			Phase:   "running",
			Cluster: strings.ToLower(d.cfg.Cluster),
		}
		for _, nd := range m.Nets {
			ip := strings.Split(nd.Address, "/")[0]
			if nd.Network == d.cfg.LinkedNetID && ip != "" {
				entry.Linked = true
				entry.IP = ip
				entry.FQDN = fmt.Sprintf("%s.%s.causeway", m.Name, strings.ToLower(d.cfg.Cluster))
				break
			}
			if entry.IP == "" && ip != "" {
				entry.IP = ip
			}
		}
		if entry.IP == "" {
			entry.IP = "unlinked"
		}
		out = append(out, entry)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Linked != out[j].Linked {
			return out[i].Linked
		}
		return out[i].Name < out[j].Name
	})
	d.mu.Lock()
	d.allLocalVMs = out
	d.mu.Unlock()
}

func (d *DashboardServer) sampleLoop(ctx context.Context) {
	d.RefreshLocalMachines(ctx)
	d.sampleOnce(ctx)

	tFast := time.NewTicker(1 * time.Second)
	tVMs := time.NewTicker(2 * time.Second)
	defer tFast.Stop()
	defer tVMs.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-tVMs.C:
			d.RefreshLocalMachines(ctx)
		case <-tFast.C:
			d.sampleOnce(ctx)
		}
	}
}

func (d *DashboardServer) sampleOnce(ctx context.Context) {
	// 1. WireGuard throughput delta
	wg := WgDumpAll(d.cfg.WgIface)
	var rx, tx uint64
	if len(wg.Peers) > 0 {
		rx = wg.Peers[0].RxBytes
		tx = wg.Peers[0].TxBytes
	}
	now := time.Now()
	d.mu.Lock()
	if !d.lastWgAt.IsZero() {
		dt := now.Sub(d.lastWgAt).Seconds()
		if dt > 0.1 {
			if rx >= d.lastWgRx {
				d.rxBytesSec = float64(rx-d.lastWgRx) / dt
			}
			if tx >= d.lastWgTx {
				d.txBytesSec = float64(tx-d.lastWgTx) / dt
			}
		}
	}
	d.lastWgRx = rx
	d.lastWgTx = tx
	d.lastWgAt = now
	d.mu.Unlock()

	// 2. NFT blocked counters + detect new drops
	nft := ReadNftCounters()
	d.mu.Lock()
	if d.hasLastNft {
		dOut := int64(nft.BlockedOutPackets) - int64(d.lastNft.BlockedOutPackets)
		dIn := int64(nft.BlockedInPackets) - int64(d.lastNft.BlockedInPackets)
		if dOut > 0 || dIn > 0 {
			d.lastNft = nft
			d.mu.Unlock()
			d.cfg.Hub.PublishLocal(
				"isolation",
				fmt.Sprintf("nftables blocked %d unlinked packet(s)", dOut+dIn),
				fmt.Sprintf("cluster %s: blocked_out=%d, blocked_in=%d", d.cfg.Cluster, nft.BlockedOutPackets, nft.BlockedInPackets),
				0,
				map[string]any{
					"blocked_out_packets": nft.BlockedOutPackets,
					"blocked_in_packets":  nft.BlockedInPackets,
				},
			)
		} else {
			d.lastNft = nft
			d.mu.Unlock()
		}
	} else {
		d.lastNft = nft
		d.hasLastNft = true
		d.mu.Unlock()
	}

	// 3. Fetch peer snapshot over wg0
	if d.cfg.PeerSyncURL != "" {
		t0 := time.Now()
		reqCtx, cancel := context.WithTimeout(ctx, 1200*time.Millisecond)
		req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, strings.TrimRight(d.cfg.PeerSyncURL, "/")+"/peer-state", nil)
		if err == nil {
			resp, err := d.httpc.Do(req)
			if err == nil {
				var snap ClusterSnapshot
				decErr := json.NewDecoder(resp.Body).Decode(&snap)
				resp.Body.Close()
				rtt := float64(time.Since(t0).Microseconds()) / 1000.0
				if decErr == nil && resp.StatusCode == http.StatusOK {
					snap.Online = true
					d.mu.Lock()
					d.peerSnap = &snap
					d.peerErr = ""
					d.peerRTTMs = rtt
					d.mu.Unlock()
					// Merge any peer events we might have missed during restart
					for i := len(snap.RecentEvents) - 1; i >= 0; i-- {
						d.cfg.Hub.PublishFromPeer(snap.RecentEvents[i])
					}
				}
			} else {
				d.mu.Lock()
				d.peerErr = err.Error()
				d.mu.Unlock()
			}
		}
		cancel()
	}
}

func (d *DashboardServer) LocalSnapshot() ClusterSnapshot {
	label, cloud, arch, subnet, behindNAT := clusterMeta(d.cfg.Cluster)
	wg := WgDumpAll(d.cfg.WgIface)
	ps := d.cfg.PathCtrl.Status()
	nft := ReadNftCounters()

	d.mu.RLock()
	vms := make([]VMEntry, len(d.allLocalVMs))
	copy(vms, d.allLocalVMs)
	rxSec := d.rxBytesSec
	txSec := d.txBytesSec
	d.mu.RUnlock()

	// Ensure linked records from RecordStore are always reflected immediately (even between 2s VM polls)
	linked := d.cfg.Store.LocalRecords()
	seenID := make(map[string]int, len(vms))
	for i, v := range vms {
		seenID[v.ID] = i
	}
	for _, r := range linked {
		if idx, ok := seenID[r.ID]; ok {
			vms[idx].Linked = true
			vms[idx].IP = r.IP
			vms[idx].FQDN = fmt.Sprintf("%s.%s.causeway", r.Name, strings.ToLower(d.cfg.Cluster))
		} else {
			vms = append(vms, VMEntry{
				ID:      r.ID,
				Name:    r.Name,
				IP:      r.IP,
				FQDN:    fmt.Sprintf("%s.%s.causeway", r.Name, strings.ToLower(d.cfg.Cluster)),
				Linked:  true,
				Phase:   "running",
				Cluster: strings.ToLower(d.cfg.Cluster),
			})
		}
	}

	return ClusterSnapshot{
		Cluster:      strings.ToLower(d.cfg.Cluster),
		Label:        label,
		Arch:         arch,
		Cloud:        cloud,
		Subnet:       subnet,
		WgIP:         hostFromAddr(d.cfg.SyncListen),
		BehindNAT:    behindNAT,
		Online:       true,
		Machines:     vms,
		WireGuard:    wg,
		Path:         ps,
		NFT:          nft,
		RxBytesSec:   rxSec,
		TxBytesSec:   txSec,
		ActiveMove:   d.cfg.Hub.ActiveMove(),
		RecentEvents: d.cfg.Hub.Events(30),
		UpdatedAt:    time.Now().UTC().Format(time.RFC3339Nano),
	}
}

func (d *DashboardServer) MergedState() DashboardState {
	local := d.LocalSnapshot()

	d.mu.RLock()
	var peer ClusterSnapshot
	hasPeer := d.peerSnap != nil
	if hasPeer {
		peer = *d.peerSnap
	}
	peerRTT := d.peerRTTMs
	d.mu.RUnlock()

	if !hasPeer {
		label, cloud, arch, subnet, behindNAT := clusterMeta(d.cfg.PeerCluster)
		remote := d.cfg.Store.RemoteRecords()
		vms := make([]VMEntry, 0, len(remote))
		for _, r := range remote {
			vms = append(vms, VMEntry{
				ID:      r.ID,
				Name:    r.Name,
				IP:      r.IP,
				FQDN:    fmt.Sprintf("%s.%s.causeway", r.Name, strings.ToLower(d.cfg.PeerCluster)),
				Linked:  true,
				Phase:   "running",
				Cluster: strings.ToLower(d.cfg.PeerCluster),
			})
		}
		peer = ClusterSnapshot{
			Cluster:   strings.ToLower(d.cfg.PeerCluster),
			Label:     label,
			Arch:      arch,
			Cloud:     cloud,
			Subnet:    subnet,
			WgIP:      hostFromAddr(strings.TrimPrefix(d.cfg.PeerSyncURL, "http://")),
			BehindNAT: behindNAT,
			Online:    false,
			Machines:  vms,
		}
	}

	// Keep Cluster A on the left and Cluster FRA on the right consistently
	clusters := []ClusterSnapshot{local, peer}
	sort.Slice(clusters, func(i, j int) bool {
		if clusters[i].Cluster == "a" {
			return true
		}
		if clusters[j].Cluster == "a" {
			return false
		}
		return clusters[i].Cluster < clusters[j].Cluster
	})

	// Build tunnel summary from whichever side runs the active PathController
	tunnel := TunnelSummary{
		Mode: "direct",
		MTU:  1392,
	}
	var ctrlSnap *ClusterSnapshot
	for i := range clusters {
		if clusters[i].Path.Enabled {
			ctrlSnap = &clusters[i]
			break
		}
	}
	if ctrlSnap != nil {
		ps := ctrlSnap.Path
		tunnel.Mode = ps.Mode
		tunnel.Auto = ps.Auto
		tunnel.Controller = ctrlSnap.Cluster
		tunnel.ActiveEndpoint = ps.ActiveEndpoint
		tunnel.DirectEndpoint = ps.DirectEndpoint
		tunnel.RelayEndpoint = ps.RelayEndpoint
		tunnel.RTTMs = ps.LastRTTMs
		tunnel.DirectRTTMs = ps.DirectRTTMs
		tunnel.RelayRTTMs = ps.RelayRTTMs
		tunnel.HandshakeAgeSec = ps.HandshakeAgeSec
		tunnel.RxBytes = ps.RxBytes
		tunnel.TxBytes = ps.TxBytes
		tunnel.RxMbps = (ctrlSnap.RxBytesSec * 8) / 1e6
		tunnel.TxMbps = (ctrlSnap.TxBytesSec * 8) / 1e6
		tunnel.FailoverCount = ps.FailoverCount
		tunnel.FailbackCount = ps.FailbackCount
		tunnel.LastSwitchReason = ps.LastSwitchReason
		if !ps.LastSwitchAt.IsZero() {
			tunnel.LastSwitchAt = ps.LastSwitchAt.UTC().Format(time.RFC3339)
		}
	} else {
		tunnel.RTTMs = peerRTT
		tunnel.DirectRTTMs = peerRTT
		tunnel.RxMbps = (local.RxBytesSec * 8) / 1e6
		tunnel.TxMbps = (local.TxBytesSec * 8) / 1e6
		if len(local.WireGuard.Peers) > 0 {
			p := local.WireGuard.Peers[0]
			tunnel.ActiveEndpoint = p.Endpoint
			tunnel.HandshakeAgeSec = p.HandshakeAgeSec
			tunnel.RxBytes = p.RxBytes
			tunnel.TxBytes = p.TxBytes
		}
	}

	var iso IsolationSummary
	for _, c := range clusters {
		iso.BlockedOutPackets += c.NFT.BlockedOutPackets
		iso.BlockedInPackets += c.NFT.BlockedInPackets
		iso.TotalBlockedPackets += c.NFT.BlockedOutPackets + c.NFT.BlockedInPackets
		iso.TotalBlockedBytes += c.NFT.BlockedOutBytes + c.NFT.BlockedInBytes
	}

	// Pick freshest MoveState across local and peer
	move := d.cfg.Hub.ActiveMove()
	if hasPeer && peer.ActiveMove != nil {
		if move == nil || peer.ActiveMove.UpdatedUnix > move.UpdatedUnix {
			move = peer.ActiveMove
		}
	}

	return DashboardState{
		GeneratedAt: time.Now().UTC().Format(time.RFC3339Nano),
		ServedBy:    strings.ToLower(d.cfg.Cluster),
		Network:     d.cfg.NetworkName,
		Clusters:    clusters,
		Tunnel:      tunnel,
		Isolation:   iso,
		Move:        move,
		Events:      d.cfg.Hub.Events(50),
	}
}

func (d *DashboardServer) RegisterPeerRoutes(mux *http.ServeMux) {
	mux.HandleFunc("/peer-state", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		snap := d.LocalSnapshot()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(snap)
	})
	mux.HandleFunc("/peer-event", d.cfg.Hub.HandlePeerEvent)
}

func (d *DashboardServer) Handler() http.Handler {
	mux := http.NewServeMux()
	sub, err := fs.Sub(uiFiles, "ui")
	if err != nil {
		log.Fatalf("embed ui fs error: %v", err)
	}
	fileSrv := http.FileServer(http.FS(sub))

	mux.HandleFunc("/api/state", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		_ = json.NewEncoder(w).Encode(d.MergedState())
	})

	mux.HandleFunc("/api/events", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		flusher, ok := w.(http.Flusher)
		if !ok {
			http.Error(w, "streaming unsupported", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("Connection", "keep-alive")
		w.Header().Set("X-Accel-Buffering", "no")

		sendState := func() {
			b, err := json.Marshal(d.MergedState())
			if err != nil {
				return
			}
			_, _ = fmt.Fprintf(w, "event: state\ndata: %s\n\n", b)
			flusher.Flush()
		}

		// Initial immediate push
		sendState()

		evCh, unsubEv := d.cfg.Hub.SubscribeEvents()
		defer unsubEv()
		wakeCh, unsubWake := d.cfg.Hub.SubscribeStateWake()
		defer unsubWake()

		ticker := time.NewTicker(600 * time.Millisecond)
		defer ticker.Stop()

		for {
			select {
			case <-r.Context().Done():
				return
			case ev := <-evCh:
				b, err := json.Marshal(ev)
				if err == nil {
					_, _ = fmt.Fprintf(w, "event: log\ndata: %s\n\n", b)
					flusher.Flush()
				}
				sendState()
			case <-wakeCh:
				sendState()
			case <-ticker.C:
				sendState()
			}
		}
	})

	mux.Handle("/", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.Error(w, "read-only dashboard", http.StatusMethodNotAllowed)
			return
		}
		fileSrv.ServeHTTP(w, r)
	}))

	return mux
}

func (d *DashboardServer) Run(ctx context.Context, listenAddr string) *http.Server {
	go d.sampleLoop(ctx)
	if listenAddr == "" {
		return nil
	}
	srv := &http.Server{
		Addr:    listenAddr,
		Handler: d.Handler(),
	}
	go func() {
		log.Printf("dashboard HTTP (read-only) listening on %s", listenAddr)
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Printf("dashboard HTTP server error: %v", err)
		}
	}()
	return srv
}
