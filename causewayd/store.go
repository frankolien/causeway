package main

import (
	"sort"
	"strings"
	"sync"
	"time"
)

type MachineRecord struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	IP   string `json:"ip"`
}

type PeerSnapshot struct {
	Cluster   string          `json:"cluster"`
	Version   uint64          `json:"version"`
	UpdatedAt string          `json:"updated_at"`
	Records   []MachineRecord `json:"records"`
}

type RecordStore struct {
	mu           sync.RWMutex
	localCluster string
	peerCluster  string
	localVer     uint64
	local        map[string]MachineRecord // id -> record
	remote       map[string]MachineRecord // id -> record
	lastEventAt  uint64
	hasEventAt   bool
}

func NewRecordStore(localCluster, peerCluster string) *RecordStore {
	return &RecordStore{
		localCluster: strings.ToLower(localCluster),
		peerCluster:  strings.ToLower(peerCluster),
		local:        make(map[string]MachineRecord),
		remote:       make(map[string]MachineRecord),
	}
}

func (s *RecordStore) SetEventAt(at uint64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.hasEventAt || at > s.lastEventAt {
		s.lastEventAt = at
		s.hasEventAt = true
	}
}

func (s *RecordStore) EventAt() (uint64, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.lastEventAt, s.hasEventAt
}

func (s *RecordStore) ReplaceLocal(recs []MachineRecord) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	next := make(map[string]MachineRecord, len(recs))
	for _, r := range recs {
		if r.ID == "" || r.Name == "" || r.IP == "" {
			continue
		}
		next[r.ID] = r
	}
	if mapsEqual(s.local, next) {
		return false
	}
	s.local = next
	s.localVer++
	return true
}

func (s *RecordStore) UpsertLocal(r MachineRecord) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if r.ID == "" || r.Name == "" || r.IP == "" {
		return false
	}
	if prev, ok := s.local[r.ID]; ok && prev == r {
		return false
	}
	s.local[r.ID] = r
	s.localVer++
	return true
}

func (s *RecordStore) RemoveLocal(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.local[id]; !ok {
		return false
	}
	delete(s.local, id)
	s.localVer++
	return true
}

func (s *RecordStore) ReplaceRemote(recs []MachineRecord) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	next := make(map[string]MachineRecord, len(recs))
	for _, r := range recs {
		if r.ID == "" || r.Name == "" || r.IP == "" {
			continue
		}
		next[r.ID] = r
	}
	if mapsEqual(s.remote, next) {
		return false
	}
	s.remote = next
	return true
}

func (s *RecordStore) LocalSnapshot() PeerSnapshot {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return PeerSnapshot{
		Cluster:   s.localCluster,
		Version:   s.localVer,
		UpdatedAt: time.Now().UTC().Format(time.RFC3339Nano),
		Records:   sortedRecords(s.local),
	}
}

func (s *RecordStore) LocalIPs() []string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return uniqueIPs(s.local)
}

func (s *RecordStore) RemoteIPs() []string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return uniqueIPs(s.remote)
}

func (s *RecordStore) Lookup(cluster, name string) (string, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	cluster = strings.ToLower(cluster)
	name = strings.ToLower(name)
	var m map[string]MachineRecord
	switch cluster {
	case s.localCluster:
		m = s.local
	case s.peerCluster:
		m = s.remote
	default:
		return "", false
	}
	for _, r := range m {
		if strings.ToLower(r.Name) == name {
			return r.IP, true
		}
	}
	return "", false
}

func (s *RecordStore) LookupLocalShort(name string) (string, bool) {
	return s.Lookup(s.localCluster, name)
}

func (s *RecordStore) Counts() (localCount, remoteCount int, ver uint64) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return len(s.local), len(s.remote), s.localVer
}

func sortedRecords(m map[string]MachineRecord) []MachineRecord {
	out := make([]MachineRecord, 0, len(m))
	for _, r := range m {
		out = append(out, r)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

func uniqueIPs(m map[string]MachineRecord) []string {
	seen := make(map[string]struct{}, len(m))
	out := make([]string, 0, len(m))
	for _, r := range m {
		if _, ok := seen[r.IP]; !ok {
			seen[r.IP] = struct{}{}
			out = append(out, r.IP)
		}
	}
	sort.Strings(out)
	return out
}

func mapsEqual(a, b map[string]MachineRecord) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if bv, ok := b[k]; !ok || bv != v {
			return false
		}
	}
	return true
}

func (s *RecordStore) LocalRecords() []MachineRecord {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return sortedRecords(s.local)
}

func (s *RecordStore) RemoteRecords() []MachineRecord {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return sortedRecords(s.remote)
}

// LookupRoaming resolves a cluster-independent <name>.causeway record.
// Prefers local if present on both clusters, otherwise returns whichever cluster hosts the VM.
func (s *RecordStore) LookupRoaming(name string) (string, string, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	name = strings.ToLower(name)
	for _, r := range s.local {
		if strings.ToLower(r.Name) == name {
			return r.IP, s.localCluster, true
		}
	}
	for _, r := range s.remote {
		if strings.ToLower(r.Name) == name {
			return r.IP, s.peerCluster, true
		}
	}
	return "", "", false
}
