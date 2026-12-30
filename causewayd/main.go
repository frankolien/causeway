package main

import (
	"context"
	"flag"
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

func main() {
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
	syncer := NewSyncServer(store, *peerSync, *nftSync)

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
	log.Printf("causewayd starting: cluster=%s peer=%s network=%s(%s) api=%s dns=%s sync=%s",
		*cluster, *peerCluster, *networkName, linkedNetID, *apiAddr, *dnsListen, *syncListen)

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

	// Start HTTP peer sync server on wg0
	httpSrv := &http.Server{
		Addr:    *syncListen,
		Handler: syncer.Handler(),
	}
	go func() {
		log.Printf("sync HTTP listening on %s", *syncListen)
		if err := httpSrv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Fatalf("sync HTTP server failed: %v", err)
		}
	}()
	go syncer.RunSyncLoop(ctx)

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
							log.Printf("event %s GetMachine(%s) error: %v", ev.Kind, ev.Machine, err)
						}
						return
					}
					if r, ok := extractLinkedRecord(m, linkedNetID); ok {
						if store.UpsertLocal(r) {
							log.Printf("event %s (at=%d): upsert %s (%s -> %s)", ev.Kind, ev.At, r.ID, r.Name, r.IP)
							if *nftSync {
								syncNftSet("linked_local", store.LocalIPs())
							}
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
					if ev.Machine != "" && store.RemoveLocal(ev.Machine) {
						log.Printf("event removed (at=%d): %s", ev.At, ev.Machine)
						if *nftSync {
							syncNftSet("linked_local", store.LocalIPs())
						}
						syncer.TriggerPush()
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
	_ = udpSrv.Shutdown()
	_ = tcpSrv.Shutdown()
}
