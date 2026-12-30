package main

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
)

type StatusResponse struct {
	Cluster        string          `json:"cluster"`
	PeerCluster    string          `json:"peer_cluster"`
	Network        string          `json:"network"`
	DNSListen      string          `json:"dns_listen"`
	SyncListen     string          `json:"sync_listen"`
	PeerSync       string          `json:"peer_sync"`
	PeerRTTMs      float64         `json:"peer_rtt_ms"`
	WireGuard      WgInfo          `json:"wireguard"`
	Path           PathStatus      `json:"path"`
	LocalMachines  []MachineRecord `json:"local_machines"`
	RemoteMachines []MachineRecord `json:"remote_machines"`
}

func measurePeerPing(ctx context.Context, peerSyncURL string) float64 {
	if peerSyncURL == "" {
		return 0
	}
	reqCtx, cancel := context.WithTimeout(ctx, 1*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, strings.TrimRight(peerSyncURL, "/")+"/ping", nil)
	if err != nil {
		return 0
	}
	c := &http.Client{Timeout: 1 * time.Second}
	t0 := time.Now()
	resp, err := c.Do(req)
	if err != nil {
		return 0
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return 0
	}
	return float64(time.Since(t0).Microseconds()) / 1000.0
}

func formatBytes(b uint64) string {
	switch {
	case b >= 1<<30:
		return fmt.Sprintf("%.2f GiB", float64(b)/float64(1<<30))
	case b >= 1<<20:
		return fmt.Sprintf("%.2f MiB", float64(b)/float64(1<<20))
	case b >= 1<<10:
		return fmt.Sprintf("%.1f KiB", float64(b)/float64(1<<10))
	default:
		return fmt.Sprintf("%d B", b)
	}
}

func formatAge(sec int64) string {
	if sec < 0 {
		return "never"
	}
	if sec < 60 {
		return fmt.Sprintf("%ds ago", sec)
	}
	if sec < 3600 {
		return fmt.Sprintf("%dm%02ds ago", sec/60, sec%60)
	}
	return fmt.Sprintf("%dh%02dm ago", sec/3600, (sec%3600)/60)
}

func runStatusCLI(args []string) {
	fs := flag.NewFlagSet("status", flag.ExitOnError)
	addr := fs.String("addr", "http://127.0.0.1:7454", "causewayd local control address")
	asJSON := fs.Bool("json", false, "output raw JSON")
	_ = fs.Parse(args)

	client := &http.Client{Timeout: 5 * time.Second}
	resp, err := client.Get(strings.TrimRight(*addr, "/") + "/status")
	if err != nil {
		fmt.Fprintf(os.Stderr, "error querying causewayd at %s: %v\n", *addr, err)
		os.Exit(1)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		fmt.Fprintf(os.Stderr, "HTTP %d: %s\n", resp.StatusCode, strings.TrimSpace(string(body)))
		os.Exit(1)
	}
	if *asJSON {
		var pretty bytes.Buffer
		if json.Indent(&pretty, body, "", "  ") == nil {
			fmt.Println(pretty.String())
		} else {
			fmt.Print(string(body))
		}
		return
	}

	var st StatusResponse
	if err := json.Unmarshal(body, &st); err != nil {
		fmt.Fprintf(os.Stderr, "parse error: %v\n", err)
		os.Exit(1)
	}

	fmt.Printf("Causeway cluster: %s <-> %s  (network: %s)\n", st.Cluster, st.PeerCluster, st.Network)

	if st.Path.Enabled {
		autoStr := "manual"
		if st.Path.Auto {
			autoStr = "auto"
		}
		fmt.Printf("Path:      %s (%s)  |  active: %s  |  RTT: %.2f ms (direct: %.2f ms, relay: %.2f ms)\n",
			st.Path.Mode, autoStr, st.Path.ActiveEndpoint, st.Path.LastRTTMs, st.Path.DirectRTTMs, st.Path.RelayRTTMs)
		fmt.Printf("Failover:  %d failovers, %d failbacks  |  last switch: %s\n",
			st.Path.FailoverCount, st.Path.FailbackCount, nonEmpty(st.Path.LastSwitchReason, "none"))
	} else {
		rttStr := "n/a"
		if st.PeerRTTMs > 0 {
			rttStr = fmt.Sprintf("%.2f ms", st.PeerRTTMs)
		}
		fmt.Printf("Path:      responder (direct/roaming)  |  peer RTT: %s\n", rttStr)
	}

	fmt.Printf("WireGuard: %s (port %d, pubkey %s)\n", st.WireGuard.Iface, st.WireGuard.ListenPort, st.WireGuard.PubKey)
	if len(st.WireGuard.Peers) == 0 {
		fmt.Printf("  (no peers)\n")
	}
	for _, p := range st.WireGuard.Peers {
		fmt.Printf("  peer %s\n", p.PubKey)
		fmt.Printf("    endpoint: %s  |  handshake: %s  |  rx: %s  tx: %s\n",
			p.Endpoint, formatAge(p.HandshakeAgeSec), formatBytes(p.RxBytes), formatBytes(p.TxBytes))
	}

	fmt.Printf("Local linked machines (%d):\n", len(st.LocalMachines))
	for _, m := range st.LocalMachines {
		fmt.Printf("  %-28s %-15s (%s)\n", fmt.Sprintf("%s.%s.causeway", m.Name, st.Cluster), m.IP, m.ID)
	}
	fmt.Printf("Remote linked machines (%d):\n", len(st.RemoteMachines))
	for _, m := range st.RemoteMachines {
		fmt.Printf("  %-28s %-15s (%s)\n", fmt.Sprintf("%s.%s.causeway", m.Name, st.PeerCluster), m.IP, m.ID)
	}
}

func nonEmpty(s, fallback string) string {
	if s == "" {
		return fallback
	}
	return s
}
