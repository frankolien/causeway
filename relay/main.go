package main

import (
	"context"
	"encoding/json"
	"flag"
	"log"
	"net"
	"net/http"
	"os/signal"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

const regPrefix = "CWREG|"

type relayStats struct {
	Listen          string  `json:"listen"`
	UptimeSec       float64 `json:"uptime_sec"`
	PeerA           string  `json:"peer_a"`
	PeerB           string  `json:"peer_b"`
	LastASeenAgoSec float64 `json:"last_a_seen_ago_sec"`
	LastBSeenAgoSec float64 `json:"last_b_seen_ago_sec"`
	PacketsAToB     uint64  `json:"packets_a_to_b"`
	BytesAToB       uint64  `json:"bytes_a_to_b"`
	PacketsBToA     uint64  `json:"packets_b_to_a"`
	BytesBToA       uint64  `json:"bytes_b_to_a"`
	DroppedUnknown  uint64  `json:"dropped_unknown"`
	DroppedUnpaired uint64  `json:"dropped_unpaired"`
	Registrations   uint64  `json:"registrations"`
}

type Relay struct {
	listenAddr string
	token      string
	allowIPs   map[string]bool
	startedAt  time.Time

	mu        sync.RWMutex
	peerA     *net.UDPAddr
	peerB     *net.UDPAddr
	lastASeen time.Time
	lastBSeen time.Time

	pktsAToB        atomic.Uint64
	bytesAToB       atomic.Uint64
	pktsBToA        atomic.Uint64
	bytesBToA       atomic.Uint64
	droppedUnknown  atomic.Uint64
	droppedUnpaired atomic.Uint64
	registrations   atomic.Uint64
}

func parseOptUDP(s string) *net.UDPAddr {
	if s == "" {
		return nil
	}
	a, err := net.ResolveUDPAddr("udp", s)
	if err != nil {
		log.Fatalf("invalid UDP addr %q: %v", s, err)
	}
	return a
}

func (r *Relay) isAllowed(ip net.IP) bool {
	if len(r.allowIPs) == 0 {
		return true
	}
	return r.allowIPs[ip.String()]
}

func sameIP(a, b *net.UDPAddr) bool {
	if a == nil || b == nil {
		return false
	}
	return a.IP.Equal(b.IP)
}

func (r *Relay) handleReg(conn *net.UDPConn, src *net.UDPAddr, payload string) {
	// Format: CWREG|<A|B>|<token>
	parts := strings.SplitN(strings.TrimSpace(payload), "|", 3)
	if len(parts) < 2 {
		return
	}
	role := strings.ToUpper(parts[1])
	tok := ""
	if len(parts) == 3 {
		tok = parts[2]
	}
	if r.token != "" && tok != r.token {
		r.droppedUnknown.Add(1)
		return
	}
	now := time.Now()
	r.mu.Lock()
	switch role {
	case "A":
		if r.peerA == nil || r.peerA.String() != src.String() {
			log.Printf("[reg] peer A registered: %s", src)
		}
		r.peerA = cloneAddr(src)
		r.lastASeen = now
	case "B":
		if r.peerB == nil || r.peerB.String() != src.String() {
			log.Printf("[reg] peer B registered: %s", src)
		}
		r.peerB = cloneAddr(src)
		r.lastBSeen = now
	default:
		r.mu.Unlock()
		return
	}
	r.mu.Unlock()
	r.registrations.Add(1)
	_, _ = conn.WriteToUDP([]byte("CWOK\n"), src)
}

func cloneAddr(a *net.UDPAddr) *net.UDPAddr {
	ipCopy := make(net.IP, len(a.IP))
	copy(ipCopy, a.IP)
	return &net.UDPAddr{IP: ipCopy, Port: a.Port, Zone: a.Zone}
}

func (r *Relay) routePacket(src *net.UDPAddr) (dst *net.UDPAddr, fromA bool) {
	now := time.Now()
	r.mu.Lock()
	defer r.mu.Unlock()

	if sameIP(src, r.peerA) {
		if r.peerA.Port != src.Port {
			log.Printf("[roam] peer A port updated: %s -> %s", r.peerA, src)
			r.peerA = cloneAddr(src)
		}
		r.lastASeen = now
		return r.peerB, true
	}
	if sameIP(src, r.peerB) {
		if r.peerB.Port != src.Port {
			log.Printf("[roam] peer B port updated: %s -> %s", r.peerB, src)
			r.peerB = cloneAddr(src)
		}
		r.lastBSeen = now
		return r.peerA, false
	}
	// Dynamic learning for an unset slot (NAT peer connecting for the first time)
	if r.peerB == nil {
		r.peerB = cloneAddr(src)
		r.lastBSeen = now
		log.Printf("[learn] peer B learned: %s", src)
		return r.peerA, false
	}
	if r.peerA == nil {
		r.peerA = cloneAddr(src)
		r.lastASeen = now
		log.Printf("[learn] peer A learned: %s", src)
		return r.peerB, true
	}
	return nil, false
}

func (r *Relay) Stats() relayStats {
	r.mu.RLock()
	defer r.mu.RUnlock()
	now := time.Now()
	st := relayStats{
		Listen:          r.listenAddr,
		UptimeSec:       now.Sub(r.startedAt).Seconds(),
		PacketsAToB:     r.pktsAToB.Load(),
		BytesAToB:       r.bytesAToB.Load(),
		PacketsBToA:     r.pktsBToA.Load(),
		BytesBToA:       r.bytesBToA.Load(),
		DroppedUnknown:  r.droppedUnknown.Load(),
		DroppedUnpaired: r.droppedUnpaired.Load(),
		Registrations:   r.registrations.Load(),
	}
	if r.peerA != nil {
		st.PeerA = r.peerA.String()
	}
	if r.peerB != nil {
		st.PeerB = r.peerB.String()
	}
	if !r.lastASeen.IsZero() {
		st.LastASeenAgoSec = now.Sub(r.lastASeen).Seconds()
	}
	if !r.lastBSeen.IsZero() {
		st.LastBSeenAgoSec = now.Sub(r.lastBSeen).Seconds()
	}
	return st
}

func main() {
	listen := flag.String("listen", ":51821", "UDP listen address for WireGuard relay")
	statsListen := flag.String("stats-listen", "127.0.0.1:7455", "HTTP stats listen address (empty to disable)")
	peerA := flag.String("peer-a", "", "optional pre-seeded Peer A UDP endpoint (ip:port)")
	peerB := flag.String("peer-b", "", "optional pre-seeded Peer B UDP endpoint (ip:port)")
	allowIPs := flag.String("allow-ips", "", "optional comma-separated allowlist of peer source IPs")
	token := flag.String("token", "", "optional shared token for CWREG registration packets")
	flag.Parse()

	allowMap := make(map[string]bool)
	for _, s := range strings.Split(*allowIPs, ",") {
		s = strings.TrimSpace(s)
		if s != "" {
			allowMap[s] = true
		}
	}

	relay := &Relay{
		listenAddr: *listen,
		token:      *token,
		allowIPs:   allowMap,
		startedAt:  time.Now(),
		peerA:      parseOptUDP(*peerA),
		peerB:      parseOptUDP(*peerB),
	}

	udpAddr, err := net.ResolveUDPAddr("udp", *listen)
	if err != nil {
		log.Fatalf("resolve listen %s: %v", *listen, err)
	}
	conn, err := net.ListenUDP("udp", udpAddr)
	if err != nil {
		log.Fatalf("listen UDP %s: %v", *listen, err)
	}
	defer conn.Close()
	_ = conn.SetReadBuffer(4 << 20)
	_ = conn.SetWriteBuffer(4 << 20)

	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer cancel()

	if *statsListen != "" {
		mux := http.NewServeMux()
		mux.HandleFunc("/stats", func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(relay.Stats())
		})
		srv := &http.Server{Addr: *statsListen, Handler: mux}
		go func() {
			log.Printf("causeway-relay stats listening on http://%s/stats", *statsListen)
			if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
				log.Printf("stats server error: %v", err)
			}
		}()
		go func() {
			<-ctx.Done()
			_ = conn.Close()
			sctx, sc := context.WithTimeout(context.Background(), 2*time.Second)
			defer sc()
			_ = srv.Shutdown(sctx)
		}()
	} else {
		go func() {
			<-ctx.Done()
			_ = conn.Close()
		}()
	}

	log.Printf("causeway-relay listening on udp %s (peerA=%v peerB=%v allowIPs=%v)",
		*listen, relay.peerA, relay.peerB, allowMap)

	buf := make([]byte, 65535)
	for {
		n, src, err := conn.ReadFromUDP(buf)
		if err != nil {
			if ctx.Err() != nil {
				log.Printf("causeway-relay shutting down")
				return
			}
			log.Printf("read error: %v", err)
			continue
		}
		if !relay.isAllowed(src.IP) {
			relay.droppedUnknown.Add(1)
			continue
		}
		if n >= len(regPrefix) && string(buf[:len(regPrefix)]) == regPrefix {
			relay.handleReg(conn, src, string(buf[:n]))
			continue
		}
		dst, fromA := relay.routePacket(src)
		if dst == nil {
			relay.droppedUnpaired.Add(1)
			continue
		}
		if _, err := conn.WriteToUDP(buf[:n], dst); err != nil {
			continue
		}
		if fromA {
			relay.pktsAToB.Add(1)
			relay.bytesAToB.Add(uint64(n))
		} else {
			relay.pktsBToA.Add(1)
			relay.bytesBToA.Add(uint64(n))
		}
	}
}
