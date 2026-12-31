package main

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/miekg/dns"
)

func extractLinkedRecord(p VirtaxPlaced, linkedNetID string) (MachineRecord, bool) {
	if p.ID == "" || p.Name == "" {
		return MachineRecord{}, false
	}
	for _, nd := range p.Nets {
		if nd.Network == linkedNetID && nd.Address != "" {
			ip := strings.Split(nd.Address, "/")[0]
			return MachineRecord{ID: p.ID, Name: p.Name, IP: ip}, true
		}
	}
	return MachineRecord{}, false
}

func runPathCLI(args []string) {
	fs := flag.NewFlagSet("path", flag.ExitOnError)
	addr := fs.String("addr", "http://127.0.0.1:7454", "causewayd local control address")
	_ = fs.Parse(args)

	action := "status"
	if fs.NArg() > 0 {
		action = fs.Arg(0)
	}
	client := &http.Client{Timeout: 5 * time.Second}
	var resp *http.Response
	var err error
	base := strings.TrimRight(*addr, "/")
	switch action {
	case "status":
		resp, err = client.Get(base + "/path")
	case "direct", "relay", "auto":
		resp, err = client.Post(base+"/path/switch?mode="+action, "text/plain", nil)
	default:
		fmt.Fprintf(os.Stderr, "usage: causeway path [--addr=http://127.0.0.1:7454] <status|direct|relay|auto>\n")
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		fmt.Fprintf(os.Stderr, "HTTP %d: %s\n", resp.StatusCode, strings.TrimSpace(string(body)))
		os.Exit(1)
	}
	var pretty bytes.Buffer
	if json.Indent(&pretty, body, "", "  ") == nil {
		fmt.Println(pretty.String())
	} else {
		fmt.Print(string(body))
	}
}

func main() {
	if len(os.Args) >= 2 {
		switch os.Args[1] {
		case "path":
			runPathCLI(os.Args[2:])
			return
		case "status":
			runStatusCLI(os.Args[2:])
			return
		case "up":
			runUpCLI(os.Args[2:])
			return
		case "move":
			runMoveCLI(os.Args[2:])
			return
		}
	}

	cluster := flag.String("cluster", "", "local cluster name (e.g. a or fra)")
	peerCluster := flag.String("peer-cluster", "", "remote cluster name (e.g. fra or a)")
	apiAddr := flag.String("api", "", "virtax control API address (host:7400)")
	apiKeyFile := flag.String("api-key-file", "", "path to virtax operator API key")
	networkName := flag.String("network", "cw-link", "linked virtax network name or ID")
	dnsListen := flag.String("dns-listen", "", "local DNS listen addr (e.g. 10.64.0.1:5353)")
	upstream := flag.String("upstream", "", "comma-separated upstream DNS servers (default: auto from host resolv.conf)")
	syncListen := flag.String("sync-listen", "", "peer sync HTTP listen addr on wg0 (e.g. 169.254.200.1:7453)")
	peerSync := flag.String("peer-sync", "", "peer sync HTTP URL (e.g. http://169.254.200.2:7453)")
	nftSync := flag.Bool("nft-sync", true, "dynamically update nftables @linked_local and @linked_remote sets")

	// Path failover, control & read-only dashboard flags
	controlListen := flag.String("control-listen", "127.0.0.1:7454", "local HTTP control listen addr (empty to disable)")
	uiListen := flag.String("ui-listen", "127.0.0.1:7456", "read-only live dashboard HTTP listen addr (empty to disable)")
	wgIface := flag.String("wg-iface", "wg0", "WireGuard interface name")
	wgPeer := flag.String("wg-peer", "", "WireGuard peer public key (enables path controller when set with direct & relay endpoints)")
	directEndpoint := flag.String("direct-endpoint", "", "direct WireGuard peer endpoint (ip:port)")
	relayEndpoint := flag.String("relay-endpoint", "", "relay WireGuard endpoint (ip:port)")
	probeInterval := flag.Duration("probe-interval", 150*time.Millisecond, "path health probe interval over wg0")
	probeTimeout := flag.Duration("probe-timeout", 100*time.Millisecond, "path health probe timeout")
	failoverThreshold := flag.Int("failover-threshold", 3, "consecutive probe failures before failing over to relay")
	failbackInterval := flag.Duration("failback-interval", 10*time.Second, "interval between direct failback probes while on relay")
	flag.Parse()

	if *cluster == "" || *peerCluster == "" || *apiAddr == "" || *dnsListen == "" || *syncListen == "" {
		log.Fatalf("required flags: --cluster --peer-cluster --api --dns-listen --sync-listen")
	}

	apiKey := os.Getenv("VIRTAX_API_KEY")
	if *apiKeyFile != "" {
		b, err := os.ReadFile(*apiKeyFile)
		if err != nil {
			log.Fatalf("read api key file %s: %v", *apiKeyFile, err)
		}
		apiKey = strings.TrimSpace(string(b))
	}
	if apiKey == "" {
		log.Fatalf("no API key provided (--api-key-file or VIRTAX_API_KEY)")
	}

	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer cancel()

	vc := NewVirtaxClient(*apiAddr, apiKey)
	store := NewRecordStore(*cluster, *peerCluster)
	hub := NewEventHub(*cluster, *peerSync)
	syncer := NewSyncServer(store, *peerSync, *nftSync, hub)
	pathCtrl := NewPathController(PathConfig{
		Iface:             *wgIface,
		PeerPubKey:        *wgPeer,
		DirectEndpoint:    *directEndpoint,
		RelayEndpoint:     *relayEndpoint,
		PeerSyncURL:       *peerSync,
		ProbeInterval:     *probeInterval,
		ProbeTimeout:      *probeTimeout,
		FailoverThreshold: *failoverThreshold,
		FailbackInterval:  *failbackInterval,
		Hub:               hub,
	})

	// Resolve linked network name -> ID
	linkedNetID := *networkName
	if !strings.HasPrefix(linkedNetID, "net_") {
		nets, err := vc.ListNetworks(ctx)
		if err != nil {
			log.Fatalf("ListNetworks failed: %v", err)
		}
		found := ""
		for _, n := range nets {
			if n.Name == *networkName || n.ID == *networkName {
				found = n.ID
				break
			}
		}
		if found == "" {
			log.Fatalf("network %q not found in cluster (got %d networks)", *networkName, len(nets))
		}
		linkedNetID = found
	}
	log.Printf("causewayd starting: cluster=%s peer=%s network=%s(%s) api=%s dns=%s sync=%s pathCtrl=%v",
		*cluster, *peerCluster, *networkName, linkedNetID, *apiAddr, *dnsListen, *syncListen, pathCtrl.Enabled())

	fullResync := func() error {
		machines, err := vc.ListMachines(ctx, linkedNetID)
		if err != nil {
			return err
		}
		var recs []MachineRecord
		for _, m := range machines {
			if r, ok := extractLinkedRecord(m, linkedNetID); ok {
				recs = append(recs, r)
			}
		}
		if store.ReplaceLocal(recs) {
			log.Printf("local resync: %d linked machines -> %v", len(recs), recs)
			if *nftSync {
				syncNftSet("linked_local", store.LocalIPs())
			}
			syncer.TriggerPush()
		}
		return nil
	}

	if err := fullResync(); err != nil {
		log.Fatalf("initial Machine/List failed: %v", err)
	}

	moveMgr := NewMoveManager(MoveConfig{
		Cluster:     *cluster,
		PeerCluster: *peerCluster,
		APIAddr:     *apiAddr,
		APIKey:      apiKey,
		LinkedNetID: linkedNetID,
		PeerURL:     *peerSync,
		Store:       store,
		Syncer:      syncer,
		FullResync:  fullResync,
		Hub:         hub,
	})

	dashSrv := NewDashboardServer(DashboardConfig{
		Cluster:     *cluster,
		PeerCluster: *peerCluster,
		NetworkName: *networkName,
		LinkedNetID: linkedNetID,
		DNSListen:   *dnsListen,
		SyncListen:  *syncListen,
		PeerSyncURL: *peerSync,
		WgIface:     *wgIface,
		Virtax:      vc,
		Store:       store,
		PathCtrl:    pathCtrl,
		Hub:         hub,
	})

	// Start HTTP peer sync, move & dashboard peer-state server on wg0
	peerMux := http.NewServeMux()
	peerMux.Handle("/", syncer.Handler())
	moveMgr.RegisterPeerRoutes(peerMux)
	dashSrv.RegisterPeerRoutes(peerMux)
	httpSrv := &http.Server{
		Addr:    *syncListen,
		Handler: peerMux,
	}
	go func() {
		log.Printf("sync HTTP listening on %s", *syncListen)
		if err := httpSrv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Fatalf("sync HTTP server failed: %v", err)
		}
	}()
	go syncer.RunSyncLoop(ctx)

	// Start local HTTP control API (for causeway path CLI & health)
	var ctrlSrv *http.Server
	if *controlListen != "" {
		ctrlMux := http.NewServeMux()
		pathCtrl.RegisterRoutes(ctrlMux)
		moveMgr.RegisterControlRoutes(ctrlMux)
		ctrlMux.Handle("/healthz", syncer.Handler())
		ctrlMux.HandleFunc("/status", func(w http.ResponseWriter, r *http.Request) {
			ps := pathCtrl.Status()
			rtt := ps.LastRTTMs
			if !ps.Enabled || rtt <= 0 {
				rtt = measurePeerPing(r.Context(), *peerSync)
			}
			resp := StatusResponse{
				Cluster:        *cluster,
				PeerCluster:    *peerCluster,
				Network:        *networkName,
				DNSListen:      *dnsListen,
				SyncListen:     *syncListen,
				PeerSync:       *peerSync,
				PeerRTTMs:      rtt,
				WireGuard:      WgDumpAll(*wgIface),
				Path:           ps,
				LocalMachines:  store.LocalRecords(),
				RemoteMachines: store.RemoteRecords(),
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(resp)
		})
		ctrlSrv = &http.Server{Addr: *controlListen, Handler: ctrlMux}
		go func() {
			log.Printf("control HTTP listening on %s", *controlListen)
			if err := ctrlSrv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
				log.Printf("control HTTP server error: %v", err)
			}
		}()
	}

	// Start read-only live dashboard HTTP server
	uiSrv := dashSrv.Run(ctx, *uiListen)

	// Start path failover controller if configured
	if pathCtrl.Enabled() {
		go pathCtrl.Run(ctx)
	}

	// Start DNS server (UDP + TCP)
	upstreams := detectUpstreams(*upstream)
	log.Printf("DNS listening on %s (udp+tcp), upstreams=%v", *dnsListen, upstreams)
	dnsHandler := NewDNSServer(store, upstreams)
	udpSrv := &dns.Server{Addr: *dnsListen, Net: "udp", Handler: dnsHandler}
	tcpSrv := &dns.Server{Addr: *dnsListen, Net: "tcp", Handler: dnsHandler}
	go func() {
		if err := udpSrv.ListenAndServe(); err != nil {
			log.Fatalf("DNS UDP failed: %v", err)
		}
	}()
	go func() {
		if err := tcpSrv.ListenAndServe(); err != nil {
			log.Fatalf("DNS TCP failed: %v", err)
		}
	}()

	// Watch virtax Cluster/Events stream with automatic reconnect
	go func() {
		for {
			if ctx.Err() != nil {
				return
			}
			after, hasAfter := store.EventAt()
			log.Printf("subscribing to Cluster/Events (after=%d hasAfter=%v)", after, hasAfter)
			err := vc.WatchEvents(ctx, after, hasAfter, func(ev VirtaxEvent) {
				if ev.At > 0 {
					store.SetEventAt(ev.At)
				}
				switch ev.Kind {
				case "created", "phase", "moved":
					if ev.Machine == "" {
						return
					}
					m, err := vc.GetMachine(ctx, ev.Machine)
					if err != nil {
						if strings.Contains(err.Error(), "status=5") { // NotFound
							if store.RemoveLocal(ev.Machine) {
								log.Printf("event %s (at=%d): removed %s", ev.Kind, ev.At, ev.Machine)
								if *nftSync {
									syncNftSet("linked_local", store.LocalIPs())
								}
								syncer.TriggerPush()
							}
						} else {
							log.Printf("event %s GetMachine(%d) error: %v", ev.Kind, ev.At, err)
						}
						return
					}
					if r, ok := extractLinkedRecord(m, linkedNetID); ok {
						if store.UpsertLocal(r) {
							log.Printf("event %s (at=%d): upsert %s (%s -> %s)", ev.Kind, ev.At, r.ID, r.Name, r.IP)
							if *nftSync {
								syncNftSet("linked_local", store.LocalIPs())
							}
							hub.PublishLocal(
								"vm_created",
								fmt.Sprintf("VM %s.%s.causeway online", r.Name, *cluster),
								fmt.Sprintf("%s (%s)", r.IP, r.ID),
								0,
								map[string]any{"machine": r.Name, "ip": r.IP, "id": r.ID},
							)
							go dashSrv.RefreshLocalMachines(ctx)
							syncer.TriggerPush()
						}
					} else if store.RemoveLocal(ev.Machine) {
						log.Printf("event %s (at=%d): unlinked %s", ev.Kind, ev.At, ev.Machine)
						if *nftSync {
							syncNftSet("linked_local", store.LocalIPs())
						}
						syncer.TriggerPush()
					}
				case "removed":
					if ev.Machine != "" {
						removed := store.RemoveLocal(ev.Machine)
						if removed {
							log.Printf("event removed (at=%d): %s", ev.At, ev.Machine)
							if *nftSync {
								syncNftSet("linked_local", store.LocalIPs())
							}
							hub.PublishLocal(
								"vm_removed",
								fmt.Sprintf("VM %s removed on %s", ev.Machine, *cluster),
								"removed from DNS and nft @linked_local",
								0,
								map[string]any{"id": ev.Machine},
							)
							syncer.TriggerPush()
						}
						go dashSrv.RefreshLocalMachines(ctx)
					}
				case "changed":
					if err := fullResync(); err != nil {
						log.Printf("event changed resync error: %v", err)
					}
				}
			})
			if ctx.Err() != nil {
				return
			}
			log.Printf("Events stream disconnected (%v); resyncing and reconnecting in 2s", err)
			time.Sleep(2 * time.Second)
			_ = fullResync()
		}
	}()

	<-ctx.Done()
	log.Printf("shutting down causewayd")
	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer shutdownCancel()
	_ = httpSrv.Shutdown(shutdownCtx)
	if ctrlSrv != nil {
		_ = ctrlSrv.Shutdown(shutdownCtx)
	}
	if uiSrv != nil {
		_ = uiSrv.Shutdown(shutdownCtx)
	}
	_ = udpSrv.Shutdown()
	_ = tcpSrv.Shutdown()
}
