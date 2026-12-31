package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type DashboardEvent struct {
	ID         string         `json:"id"`
	Timestamp  string         `json:"ts"`
	UnixMs     int64          `json:"unix_ms"`
	Cluster    string         `json:"cluster"`
	Kind       string         `json:"kind"`
	Title      string         `json:"title"`
	Detail     string         `json:"detail,omitempty"`
	DurationMs float64        `json:"duration_ms,omitempty"`
	Data       map[string]any `json:"data,omitempty"`
}

type MoveState struct {
	Active       bool               `json:"active"`
	TransferID   string             `json:"transfer_id,omitempty"`
	Machine      string             `json:"machine,omitempty"`
	FromCluster  string             `json:"from_cluster,omitempty"`
	ToCluster    string             `json:"to_cluster,omitempty"`
	Phase        string             `json:"phase,omitempty"`
	Message      string             `json:"message,omitempty"`
	PhaseMs      map[string]float64 `json:"phase_ms,omitempty"`
	BytesSent    int64              `json:"bytes_sent,omitempty"`
	TotalBytes   int64              `json:"total_bytes,omitempty"`
	TransferMbps float64            `json:"transfer_mbps,omitempty"`
	DowntimeMs   float64            `json:"downtime_ms,omitempty"`
	TotalMs      float64            `json:"total_ms,omitempty"`
	SHA256       string             `json:"sha256,omitempty"`
	SourceIP     string             `json:"source_ip,omitempty"`
	TargetIP     string             `json:"target_ip,omitempty"`
	Error        string             `json:"error,omitempty"`
	StartedAt    string             `json:"started_at,omitempty"`
	UpdatedAt    string             `json:"updated_at,omitempty"`
	UpdatedUnix  int64              `json:"updated_unix_ms,omitempty"`
}

type EventHub struct {
	cluster string
	peerURL string
	httpc   *http.Client
	seq     atomic.Uint64

	mu         sync.RWMutex
	events     []DashboardEvent
	seen       map[string]struct{}
	subs       map[chan DashboardEvent]struct{}
	stateSubs  map[chan struct{}]struct{}
	activeMove *MoveState
}

func NewEventHub(cluster, peerURL string) *EventHub {
	return &EventHub{
		cluster:   strings.ToLower(cluster),
		peerURL:   strings.TrimRight(peerURL, "/"),
		httpc:     &http.Client{Timeout: 2 * time.Second},
		seen:      make(map[string]struct{}),
		subs:      make(map[chan DashboardEvent]struct{}),
		stateSubs: make(map[chan struct{}]struct{}),
	}
}

func (h *EventHub) nextID() string {
	n := h.seq.Add(1)
	return fmt.Sprintf("%s-%d-%d", h.cluster, time.Now().UnixNano(), n)
}

func (h *EventHub) PublishLocal(kind, title, detail string, durationMs float64, data map[string]any) {
	if h == nil {
		return
	}
	now := time.Now().UTC()
	ev := DashboardEvent{
		ID:         h.nextID(),
		Timestamp:  now.Format(time.RFC3339Nano),
		UnixMs:     now.UnixMilli(),
		Cluster:    h.cluster,
		Kind:       kind,
		Title:      title,
		Detail:     detail,
		DurationMs: durationMs,
		Data:       data,
	}
	h.recordAndBroadcast(ev)
	if h.peerURL != "" {
		go h.forwardToPeer(ev)
	}
}

func (h *EventHub) PublishFromPeer(ev DashboardEvent) {
	if h == nil || ev.ID == "" {
		return
	}
	h.recordAndBroadcast(ev)
}

func (h *EventHub) recordAndBroadcast(ev DashboardEvent) {
	h.mu.Lock()
	if _, dup := h.seen[ev.ID]; dup {
		h.mu.Unlock()
		return
	}
	h.seen[ev.ID] = struct{}{}
	// Prepend newest first, cap at 100
	h.events = append([]DashboardEvent{ev}, h.events...)
	if len(h.events) > 100 {
		dropped := h.events[100:]
		h.events = h.events[:100]
		for _, d := range dropped {
			delete(h.seen, d.ID)
		}
	}
	h.applyMoveEventLocked(ev)

	subs := make([]chan DashboardEvent, 0, len(h.subs))
	for ch := range h.subs {
		subs = append(subs, ch)
	}
	stateSubs := make([]chan struct{}, 0, len(h.stateSubs))
	for ch := range h.stateSubs {
		stateSubs = append(stateSubs, ch)
	}
	h.mu.Unlock()

	for _, ch := range subs {
		select {
		case ch <- ev:
		default:
		}
	}
	for _, ch := range stateSubs {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}

func (h *EventHub) applyMoveEventLocked(ev DashboardEvent) {
	if ev.Kind != "move_phase" && ev.Kind != "move_done" && ev.Kind != "move_error" {
		return
	}
	if ev.Data == nil {
		return
	}
	str := func(k string) string {
		if v, ok := ev.Data[k].(string); ok {
			return v
		}
		return ""
	}
	num := func(k string) float64 {
		switch v := ev.Data[k].(type) {
		case float64:
			return v
		case int:
			return float64(v)
		case int64:
			return float64(v)
		}
		return 0
	}

	tid := str("transfer_id")
	if h.activeMove == nil || (tid != "" && h.activeMove.TransferID != tid) {
		h.activeMove = &MoveState{
			TransferID: tid,
			PhaseMs:    make(map[string]float64),
			StartedAt:  ev.Timestamp,
		}
	}
	ms := h.activeMove
	if ms.PhaseMs == nil {
		ms.PhaseMs = make(map[string]float64)
	}
	if v := str("machine"); v != "" {
		ms.Machine = v
	}
	if v := str("from"); v != "" {
		ms.FromCluster = v
	}
	if v := str("to"); v != "" {
		ms.ToCluster = v
	}
	if v := str("phase"); v != "" {
		ms.Phase = v
	}
	ms.Message = ev.Detail
	if ms.Message == "" {
		ms.Message = ev.Title
	}
	if v := num("bytes_sent"); v > 0 {
		ms.BytesSent = int64(v)
	}
	if v := num("total_bytes"); v > 0 {
		ms.TotalBytes = int64(v)
	}
	if v := num("mbps"); v > 0 {
		ms.TransferMbps = v
	}
	if v := str("sha256"); v != "" {
		ms.SHA256 = v
	}
	if v := str("source_ip"); v != "" {
		ms.SourceIP = v
	}
	if v := str("target_ip"); v != "" {
		ms.TargetIP = v
	}
	if ev.DurationMs > 0 && ms.Phase != "" {
		ms.PhaseMs[ms.Phase] = ev.DurationMs
	}
	for _, pk := range []string{"point", "quiesce", "transfer", "restore", "cutover"} {
		if v := num(pk + "_ms"); v > 0 {
			ms.PhaseMs[pk] = v
		}
	}
	if v := num("downtime_ms"); v > 0 {
		ms.DowntimeMs = v
	}
	if v := num("total_ms"); v > 0 {
		ms.TotalMs = v
	}

	ms.UpdatedAt = ev.Timestamp
	ms.UpdatedUnix = ev.UnixMs

	switch ev.Kind {
	case "move_phase":
		ms.Active = true
		ms.Error = ""
	case "move_done":
		ms.Active = false
		ms.Phase = "done"
		ms.Error = ""
	case "move_error":
		ms.Active = false
		ms.Phase = "error"
		ms.Error = str("error")
	}
}

func (h *EventHub) forwardToPeer(ev DashboardEvent) {
	b, err := json.Marshal(ev)
	if err != nil {
		return
	}
	resp, err := h.httpc.Post(h.peerURL+"/peer-event", "application/json", bytes.NewReader(b))
	if err != nil {
		return
	}
	resp.Body.Close()
}

func (h *EventHub) Events(limit int) []DashboardEvent {
	if h == nil {
		return nil
	}
	h.mu.RLock()
	defer h.mu.RUnlock()
	if limit <= 0 || limit > len(h.events) {
		limit = len(h.events)
	}
	out := make([]DashboardEvent, limit)
	copy(out, h.events[:limit])
	return out
}

func (h *EventHub) ActiveMove() *MoveState {
	if h == nil {
		return nil
	}
	h.mu.RLock()
	defer h.mu.RUnlock()
	if h.activeMove == nil {
		return nil
	}
	cp := *h.activeMove
	cp.PhaseMs = make(map[string]float64, len(h.activeMove.PhaseMs))
	for k, v := range h.activeMove.PhaseMs {
		cp.PhaseMs[k] = v
	}
	return &cp
}

func (h *EventHub) SubscribeEvents() (chan DashboardEvent, func()) {
	ch := make(chan DashboardEvent, 32)
	h.mu.Lock()
	h.subs[ch] = struct{}{}
	h.mu.Unlock()
	return ch, func() {
		h.mu.Lock()
		delete(h.subs, ch)
		h.mu.Unlock()
	}
}

func (h *EventHub) SubscribeStateWake() (chan struct{}, func()) {
	ch := make(chan struct{}, 4)
	h.mu.Lock()
	h.stateSubs[ch] = struct{}{}
	h.mu.Unlock()
	return ch, func() {
		h.mu.Lock()
		delete(h.stateSubs, ch)
		h.mu.Unlock()
	}
}

func (h *EventHub) HandlePeerEvent(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var ev DashboardEvent
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&ev); err != nil {
		http.Error(w, "bad json: "+err.Error(), http.StatusBadRequest)
		return
	}
	h.PublishFromPeer(ev)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte("ok\n"))
}

// NotifyStateChange wakes SSE listeners to push a fresh merged state frame.
func (h *EventHub) NotifyStateChange() {
	if h == nil {
		return
	}
	h.mu.RLock()
	subs := make([]chan struct{}, 0, len(h.stateSubs))
	for ch := range h.stateSubs {
		subs = append(subs, ch)
	}
	h.mu.RUnlock()
	for _, ch := range subs {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}

func init() {
	_ = log.LstdFlags
}
