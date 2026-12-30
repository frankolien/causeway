package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"strings"
	"time"
)

type SyncServer struct {
	store   *RecordStore
	peerURL string
	nftSync bool
	httpc   *http.Client
	pushCh  chan struct{}
}

func NewSyncServer(store *RecordStore, peerURL string, nftSync bool) *SyncServer {
	return &SyncServer{
		store:   store,
		peerURL: strings.TrimRight(peerURL, "/"),
		nftSync: nftSync,
		httpc:   &http.Client{Timeout: 4 * time.Second},
		pushCh:  make(chan struct{}, 1),
	}
}

func (s *SyncServer) TriggerPush() {
	select {
	case s.pushCh <- struct{}{}:
	default:
	}
}

func (s *SyncServer) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/ping", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("pong\n"))
	})
	mux.HandleFunc("/records", func(w http.ResponseWriter, r *http.Request) {
		snap := s.store.LocalSnapshot()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(snap)
	})
	mux.HandleFunc("/peer", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		var snap PeerSnapshot
		if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&snap); err != nil {
			http.Error(w, "bad json: "+err.Error(), http.StatusBadRequest)
			return
		}
		if s.store.ReplaceRemote(snap.Records) {
			log.Printf("peer push from %s (v%d): %d records -> %v", snap.Cluster, snap.Version, len(snap.Records), snap.Records)
			if s.nftSync {
				syncNftSet("linked_remote", s.store.RemoteIPs())
			}
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok\n"))
	})
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
		lc, rc, ver := s.store.Counts()
		at, _ := s.store.EventAt()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"cluster":       s.store.localCluster,
			"peer_cluster":  s.store.peerCluster,
			"local_count":   lc,
			"remote_count":  rc,
			"local_version": ver,
			"last_event_at": at,
		})
	})
	return mux
}

func (s *SyncServer) pushOnce(ctx context.Context) error {
	if s.peerURL == "" {
		return nil
	}
	snap := s.store.LocalSnapshot()
	body, err := json.Marshal(snap)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.peerURL+"/peer", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := s.httpc.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("peer push status %d", resp.StatusCode)
	}
	return nil
}

func (s *SyncServer) pullOnce(ctx context.Context) error {
	if s.peerURL == "" {
		return nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.peerURL+"/records", nil)
	if err != nil {
		return err
	}
	resp, err := s.httpc.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("peer pull status %d", resp.StatusCode)
	}
	var snap PeerSnapshot
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&snap); err != nil {
		return err
	}
	if s.store.ReplaceRemote(snap.Records) {
		log.Printf("peer pull from %s (v%d): %d records -> %v", snap.Cluster, snap.Version, len(snap.Records), snap.Records)
		if s.nftSync {
			syncNftSet("linked_remote", s.store.RemoteIPs())
		}
	}
	return nil
}

func (s *SyncServer) RunSyncLoop(ctx context.Context) {
	// Initial push + pull right at startup
	_ = s.pushOnce(ctx)
	_ = s.pullOnce(ctx)

	ticker := time.NewTicker(10 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-s.pushCh:
			if err := s.pushOnce(ctx); err != nil {
				log.Printf("push to peer failed: %v", err)
			}
		case <-ticker.C:
			if err := s.pullOnce(ctx); err != nil {
				log.Printf("periodic pull from peer failed: %v", err)
			}
			if err := s.pushOnce(ctx); err != nil {
				log.Printf("periodic push to peer failed: %v", err)
			}
		}
	}
}
