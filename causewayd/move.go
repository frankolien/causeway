package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

type MoveConfig struct {
	Cluster     string
	PeerCluster string
	APIAddr     string
	APIKey      string
	LinkedNetID string
	PeerURL     string
	Store       *RecordStore
	Syncer      *SyncServer
	FullResync  func() error
	Hub         *EventHub
}

type MoveManager struct {
	cfg      MoveConfig
	apiHost  string
	vxPath   string
	httpc    *http.Client
	mu       sync.Mutex
	incoming map[string]*incomingMove
}

type incomingMove struct {
	Spec     MoveInitRequest
	Dir      string
	DataPath string
	Offset   int64
}

type MoveRequest struct {
	Machine    string   `json:"machine"`
	To         string   `json:"to"`
	StatePaths []string `json:"state_paths"`
	QuiesceCmd string   `json:"quiesce_cmd,omitempty"`
	HealthPort int      `json:"health_port,omitempty"`
	TransferID string   `json:"transfer_id,omitempty"`
	ChunkSize  int64    `json:"chunk_size,omitempty"`
	KeepSource bool     `json:"keep_source,omitempty"`
	KeepPoint  bool     `json:"keep_point"`
}

type MoveInitRequest struct {
	TransferID  string            `json:"transfer_id"`
	MachineName string            `json:"machine_name"`
	Image       string            `json:"image"`
	CPUs        int               `json:"cpus"`
	MemoryBytes int64             `json:"memory_bytes"`
	Command     []string          `json:"command"`
	Args        []string          `json:"args"`
	Env         map[string]string `json:"env"`
	Workdir     string            `json:"workdir"`
	User        string            `json:"user"`
	TotalSize   int64             `json:"total_size"`
	SHA256      string            `json:"sha256"`
}

type MoveInitResponse struct {
	TransferID string `json:"transfer_id"`
	Offset     int64  `json:"offset"`
}

type MoveChunkResponse struct {
	Offset int64 `json:"offset"`
}

type MoveCommitRequest struct {
	TransferID string `json:"transfer_id"`
	SHA256     string `json:"sha256"`
	HealthPort int    `json:"health_port,omitempty"`
}

type MoveCommitResponse struct {
	MachineID      string  `json:"machine_id"`
	DiskID         string  `json:"disk_id"`
	IP             string  `json:"ip"`
	SHA256         string  `json:"sha256"`
	TargetDiskMs   float64 `json:"target_disk_ms"`
	TargetCreateMs float64 `json:"target_create_ms"`
	StateRestoreMs float64 `json:"state_restore_ms"`
	HealthWaitMs   float64 `json:"health_wait_ms"`
}

type MoveResult struct {
	MachineName    string  `json:"machine_name"`
	SourceCluster  string  `json:"source_cluster"`
	TargetCluster  string  `json:"target_cluster"`
	SourceID       string  `json:"source_id"`
	SourceIP       string  `json:"source_ip"`
	TargetID       string  `json:"target_id"`
	TargetIP       string  `json:"target_ip"`
	RoamingName    string  `json:"roaming_name"`
	RollbackPoint  string  `json:"rollback_point"`
	Image          string  `json:"image"`
	TransferID     string  `json:"transfer_id"`
	TransferBytes  int64   `json:"transfer_bytes"`
	ResumedFrom    int64   `json:"resumed_from"`
	SHA256         string  `json:"sha256"`
	PointCaptureMs float64 `json:"point_capture_ms"`
	QuiescePackMs  float64 `json:"quiesce_pack_ms"`
	TransferMs     float64 `json:"transfer_ms"`
	TransferMbps   float64 `json:"transfer_mbps"`
	TargetDiskMs   float64 `json:"target_disk_ms"`
	TargetCreateMs float64 `json:"target_create_ms"`
	StateRestoreMs float64 `json:"state_restore_ms"`
	HealthWaitMs   float64 `json:"health_wait_ms"`
	DNSCutoverMs   float64 `json:"dns_cutover_ms"`
	DowntimeMs     float64 `json:"downtime_ms"`
	TotalElapsedMs float64 `json:"total_elapsed_ms"`
}

type MoveEvent struct {
	Phase      string      `json:"phase"`
	Message    string      `json:"message,omitempty"`
	BytesSent  int64       `json:"bytes_sent,omitempty"`
	TotalBytes int64       `json:"total_bytes,omitempty"`
	Mbps       float64     `json:"mbps,omitempty"`
	Done       bool        `json:"done,omitempty"`
	Result     *MoveResult `json:"result,omitempty"`
	Error      string      `json:"error,omitempty"`
}

// JSON structs for vx CLI output
type vxMachineJSON struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Phase  string `json:"phase"`
	Inside struct {
		Command []string          `json:"command"`
		Args    []string          `json:"args"`
		Env     map[string]string `json:"env"`
		User    string            `json:"user"`
		Workdir string            `json:"workdir"`
	} `json:"inside"`
	Shape struct {
		CPUs    int    `json:"cpus"`
		Kind    string `json:"kind"`
		Memory  int64  `json:"memory"`
		Devices []struct {
			Kind    string `json:"kind"`
			Name    string `json:"name"`
			Disk    string `json:"disk"`
			Network string `json:"network"`
			Address string `json:"address"`
		} `json:"devices"`
	} `json:"shape"`
}

type vxDiskJSON struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Ready bool   `json:"ready"`
	Says  struct {
		Image string `json:"image"`
	} `json:"says"`
}

func NewMoveManager(cfg MoveConfig) *MoveManager {
	apiHost := cfg.APIAddr
	if h, _, err := net.SplitHostPort(cfg.APIAddr); err == nil && h != "" {
		apiHost = h
	}
	vxPath := "vx"
	for _, p := range []string{"/usr/local/bin/vx", "/home/hi/.local/bin/vx", "/home/boxd/.local/bin/vx"} {
		if _, err := os.Stat(p); err == nil {
			vxPath = p
			break
		}
	}
	return &MoveManager{
		cfg:     cfg,
		apiHost: apiHost,
		vxPath:  vxPath,
		httpc: &http.Client{
			Timeout: 10 * time.Minute,
		},
		incoming: make(map[string]*incomingMove),
	}
}

func (m *MoveManager) vx(ctx context.Context, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, m.vxPath, args...)
	cmd.Env = append(os.Environ(),
		"VIRTAX_API="+m.apiHost,
		"VIRTAX_API_KEY="+m.cfg.APIKey,
	)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = strings.TrimSpace(stdout.String())
		}
		return stdout.Bytes(), fmt.Errorf("vx %s: %v (%s)", strings.Join(args, " "), err, msg)
	}
	return stdout.Bytes(), nil
}

func (m *MoveManager) RegisterPeerRoutes(mux *http.ServeMux) {
	mux.HandleFunc("/move/init", m.handlePeerInit)
	mux.HandleFunc("/move/chunk", m.handlePeerChunk)
	mux.HandleFunc("/move/commit", m.handlePeerCommit)
}

func (m *MoveManager) RegisterControlRoutes(mux *http.ServeMux) {
	mux.HandleFunc("/move", m.handleControlMove)
}

func (m *MoveManager) handlePeerInit(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req MoveInitRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, 2<<20)).Decode(&req); err != nil {
		http.Error(w, "bad json: "+err.Error(), http.StatusBadRequest)
		return
	}
	if req.TransferID == "" || req.MachineName == "" || req.Image == "" {
		http.Error(w, "missing transfer_id, machine_name, or image", http.StatusBadRequest)
		return
	}
	// Sanitize transfer_id
	cleanID := filepath.Base(req.TransferID)
	dir := filepath.Join("/tmp/causeway-move", cleanID)
	if err := os.MkdirAll(dir, 0700); err != nil {
		http.Error(w, "mkdir failed: "+err.Error(), http.StatusInternalServerError)
		return
	}
	dataPath := filepath.Join(dir, "state.tar.gz")

	var offset int64
	if st, err := os.Stat(dataPath); err == nil {
		if st.Size() <= req.TotalSize {
			offset = st.Size()
		} else {
			_ = os.Remove(dataPath)
			offset = 0
		}
	}

	m.mu.Lock()
	m.incoming[cleanID] = &incomingMove{
		Spec:     req,
		Dir:      dir,
		DataPath: dataPath,
		Offset:   offset,
	}
	m.mu.Unlock()

	log.Printf("move/init: id=%s machine=%s image=%s total=%d resume_offset=%d",
		cleanID, req.MachineName, req.Image, req.TotalSize, offset)

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(MoveInitResponse{
		TransferID: cleanID,
		Offset:     offset,
	})
}

func (m *MoveManager) handlePeerChunk(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPut {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	cleanID := filepath.Base(r.URL.Query().Get("id"))
	offStr := r.URL.Query().Get("offset")
	offset, err := strconv.ParseInt(offStr, 10, 64)
	if err != nil || offset < 0 {
		http.Error(w, "invalid offset", http.StatusBadRequest)
		return
	}
	wantHash := strings.ToLower(strings.TrimSpace(r.Header.Get("X-Chunk-SHA256")))

	m.mu.Lock()
	inc, ok := m.incoming[cleanID]
	m.mu.Unlock()
	if !ok {
		http.Error(w, "unknown transfer_id", http.StatusNotFound)
		return
	}

	body, err := io.ReadAll(io.LimitReader(r.Body, 16<<20))
	if err != nil {
		http.Error(w, "read body: "+err.Error(), http.StatusBadRequest)
		return
	}
	if wantHash != "" {
		sum := sha256.Sum256(body)
		gotHash := hex.EncodeToString(sum[:])
		if gotHash != wantHash {
			http.Error(w, fmt.Sprintf("chunk sha256 mismatch: got %s want %s", gotHash, wantHash), http.StatusConflict)
			return
		}
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	if offset > inc.Offset {
		http.Error(w, fmt.Sprintf("offset gap: got %d expected %d", offset, inc.Offset), http.StatusConflict)
		return
	}
	if offset+int64(len(body)) <= inc.Offset {
		// Idempotent retry of already committed chunk
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(MoveChunkResponse{Offset: inc.Offset})
		return
	}

	f, err := os.OpenFile(inc.DataPath, os.O_CREATE|os.O_WRONLY, 0600)
	if err != nil {
		http.Error(w, "open data file: "+err.Error(), http.StatusInternalServerError)
		return
	}
	defer f.Close()
	if _, err := f.WriteAt(body, offset); err != nil {
		http.Error(w, "write chunk: "+err.Error(), http.StatusInternalServerError)
		return
	}
	if offset+int64(len(body)) > inc.Offset {
		inc.Offset = offset + int64(len(body))
	}

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(MoveChunkResponse{Offset: inc.Offset})
}

func (m *MoveManager) ensureBaseDisk(ctx context.Context, image string) (string, error) {
	sum := sha256.Sum256([]byte(image))
	baseName := "cw-base-" + hex.EncodeToString(sum[:4])

	out, err := m.vx(ctx, "disk", "list", "--json")
	if err == nil {
		var resp struct {
			Disks []vxDiskJSON `json:"disks"`
		}
		if json.Unmarshal(out, &resp) == nil {
			for _, d := range resp.Disks {
				if d.Name == baseName && d.Ready {
					return d.ID, nil
				}
			}
		}
	}

	log.Printf("move/commit: creating cached base disk %s from %s", baseName, image)
	out, err = m.vx(ctx, "disk", "from-image", image, "--name", baseName, "--json")
	if err != nil {
		return "", err
	}
	var created vxDiskJSON
	if err := json.Unmarshal(out, &created); err != nil {
		return "", fmt.Errorf("parse disk from-image: %w", err)
	}
	if _, err := m.vx(ctx, "disk", "wait", created.ID); err != nil {
		return "", err
	}
	return created.ID, nil
}

func (m *MoveManager) handlePeerCommit(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req MoveCommitRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&req); err != nil {
		http.Error(w, "bad json: "+err.Error(), http.StatusBadRequest)
		return
	}
	cleanID := filepath.Base(req.TransferID)
	m.mu.Lock()
	inc, ok := m.incoming[cleanID]
	m.mu.Unlock()
	if !ok {
		http.Error(w, "unknown transfer_id", http.StatusNotFound)
		return
	}

	// Verify whole-file SHA-256
	gotHash, err := fileSHA256(inc.DataPath)
	if err != nil {
		http.Error(w, "hash data file: "+err.Error(), http.StatusInternalServerError)
		return
	}
	wantHash := strings.ToLower(strings.TrimSpace(req.SHA256))
	if wantHash == "" {
		wantHash = strings.ToLower(strings.TrimSpace(inc.Spec.SHA256))
	}
	if wantHash != "" && gotHash != wantHash {
		http.Error(w, fmt.Sprintf("full sha256 mismatch: got %s want %s", gotHash, wantHash), http.StatusConflict)
		return
	}

	ctx := r.Context()
	spec := inc.Spec

	// 1. Provision boot disk via cached CoW copy
	tDisk := time.Now()
	baseDiskID, err := m.ensureBaseDisk(ctx, spec.Image)
	if err != nil {
		http.Error(w, "ensure base disk: "+err.Error(), http.StatusInternalServerError)
		return
	}
	diskName := fmt.Sprintf("%s-boot-%d", spec.MachineName, time.Now().Unix())
	copyOut, err := m.vx(ctx, "disk", "copy", baseDiskID, "--name", diskName, "--json")
	if err != nil {
		http.Error(w, "disk copy: "+err.Error(), http.StatusInternalServerError)
		return
	}
	var newDisk vxDiskJSON
	if err := json.Unmarshal(copyOut, &newDisk); err != nil {
		http.Error(w, "parse disk copy: "+err.Error(), http.StatusInternalServerError)
		return
	}
	if _, err := m.vx(ctx, "disk", "wait", newDisk.ID); err != nil {
		http.Error(w, "disk wait: "+err.Error(), http.StatusInternalServerError)
		return
	}
	targetDiskMs := float64(time.Since(tDisk).Microseconds()) / 1000.0

	// 2. Create target Virtax microVM with gated entrypoint so state is restored BEFORE app starts
	tCreate := time.Now()
	cpus := spec.CPUs
	if cpus < 1 {
		cpus = 1
	}
	memMiB := spec.MemoryBytes / (1024 * 1024)
	if memMiB < 128 {
		memMiB = 512
	}

	createArgs := []string{
		"machine", "create", newDisk.ID,
		"--name", spec.MachineName,
		"--cpus", strconv.Itoa(cpus),
		"--memory", fmt.Sprintf("%dM", memMiB),
		"--net", "eth0=" + m.cfg.LinkedNetID,
		"--wait",
		"--json",
	}
	if spec.Workdir != "" {
		createArgs = append(createArgs, "--workdir", spec.Workdir)
	}
	if spec.User != "" {
		createArgs = append(createArgs, "--user", spec.User)
	}
	for k, v := range spec.Env {
		if k == "" || k == "HOSTNAME" || k == "CAUSEWAY_CLUSTER" {
			continue
		}
		createArgs = append(createArgs, "--env", k+"="+v)
	}
	// Inject CAUSEWAY_CLUSTER so workload knows which cloud it is running on
	createArgs = append(createArgs, "--env", "CAUSEWAY_CLUSTER="+m.cfg.Cluster)

	origCmd := append([]string{}, spec.Command...)
	origCmd = append(origCmd, spec.Args...)
	// Unwrap our own /run/.cw-go gate if this VM was previously moved (supports unlimited round-trip moves)
	if len(origCmd) >= 4 && strings.Contains(origCmd[2], "/run/.cw-go") && origCmd[3] == "--" {
		origCmd = origCmd[4:]
	}
	if len(origCmd) == 0 {
		origCmd = []string{"sleep", "86400"}
	}
	// Gate start on /run/.cw-go so tar restore completes before app PID 1 execs
	createArgs = append(createArgs,
		"--command", "/bin/sh",
		"--", "-c", `while [ ! -f /run/.cw-go ]; do sleep 0.02; done; rm -f /run/.cw-go; exec "$@"`, "--",
	)
	createArgs = append(createArgs, origCmd...)

	createOut, err := m.vx(ctx, createArgs...)
	if err != nil {
		http.Error(w, "machine create: "+err.Error(), http.StatusInternalServerError)
		return
	}
	var created vxMachineJSON
	if err := json.Unmarshal(createOut, &created); err != nil {
		http.Error(w, "parse machine create: "+err.Error(), http.StatusInternalServerError)
		return
	}
	targetCreateMs := float64(time.Since(tCreate).Microseconds()) / 1000.0

	// Extract IP on linked network
	newIP := ""
	for _, dev := range created.Shape.Devices {
		if dev.Kind == "net" && dev.Network == m.cfg.LinkedNetID && dev.Address != "" {
			newIP = strings.Split(dev.Address, "/")[0]
			break
		}
	}

	// 3. Push state tarball into target VM via Virtax Fs/Write, extract, and release gate!
	tRestore := time.Now()
	if _, err := m.vx(ctx, "machine", "fs", "write", created.ID, "/tmp/cw-state.tar.gz", "--input", inc.DataPath); err != nil {
		http.Error(w, "fs write: "+err.Error(), http.StatusInternalServerError)
		return
	}
	if _, err := m.vx(ctx, "machine", "exec", created.ID, "--", "sh", "-c",
		"tar -xzf /tmp/cw-state.tar.gz -C / && rm -f /tmp/cw-state.tar.gz && touch /run/.cw-go"); err != nil {
		http.Error(w, "extract state: "+err.Error(), http.StatusInternalServerError)
		return
	}
	stateRestoreMs := float64(time.Since(tRestore).Microseconds()) / 1000.0

	// 4. Optional TCP health check on target VM
	var healthWaitMs float64
	if req.HealthPort > 0 && newIP != "" {
		tHealth := time.Now()
		deadline := time.Now().Add(15 * time.Second)
		addr := net.JoinHostPort(newIP, strconv.Itoa(req.HealthPort))
		for time.Now().Before(deadline) {
			conn, err := net.DialTimeout("tcp", addr, 150*time.Millisecond)
			if err == nil {
				_ = conn.Close()
				break
			}
			time.Sleep(30 * time.Millisecond)
		}
		healthWaitMs = float64(time.Since(tHealth).Microseconds()) / 1000.0
	}

	// 5. Immediate resync & peer push so DNS updates immediately
	if m.cfg.FullResync != nil {
		_ = m.cfg.FullResync()
	}
	if m.cfg.Syncer != nil {
		m.cfg.Syncer.TriggerPush()
	}

	// Clean up temp dir
	m.mu.Lock()
	delete(m.incoming, cleanID)
	m.mu.Unlock()
	_ = os.RemoveAll(inc.Dir)

	log.Printf("move/commit: machine=%s id=%s ip=%s sha256=%s disk=%.1fms create=%.1fms restore=%.1fms",
		spec.MachineName, created.ID, newIP, gotHash[:12], targetDiskMs, targetCreateMs, stateRestoreMs)

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(MoveCommitResponse{
		MachineID:      created.ID,
		DiskID:         newDisk.ID,
		IP:             newIP,
		SHA256:         gotHash,
		TargetDiskMs:   targetDiskMs,
		TargetCreateMs: targetCreateMs,
		StateRestoreMs: stateRestoreMs,
		HealthWaitMs:   healthWaitMs,
	})
}

func (m *MoveManager) handleControlMove(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req MoveRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&req); err != nil {
		http.Error(w, "bad json: "+err.Error(), http.StatusBadRequest)
		return
	}
	if req.Machine == "" {
		http.Error(w, "machine is required", http.StatusBadRequest)
		return
	}
	if req.To == "" {
		req.To = m.cfg.PeerCluster
	}
	if strings.ToLower(req.To) != strings.ToLower(m.cfg.PeerCluster) {
		http.Error(w, fmt.Sprintf("unknown target cluster %q (peer is %q)", req.To, m.cfg.PeerCluster), http.StatusBadRequest)
		return
	}
	if len(req.StatePaths) == 0 {
		req.StatePaths = []string{"/var/lib/state"}
	}
	if req.ChunkSize <= 0 {
		req.ChunkSize = 1 << 20 // 1 MiB
	}
	if req.TransferID == "" {
		req.TransferID = fmt.Sprintf("mv-%s-%d", req.Machine, time.Now().UnixNano())
	}

	w.Header().Set("Content-Type", "application/x-ndjson")
	flusher, _ := w.(http.Flusher)
	emit := func(ev MoveEvent) {
		b, _ := json.Marshal(ev)
		_, _ = w.Write(b)
		_, _ = w.Write([]byte("\n"))
		if flusher != nil {
			flusher.Flush()
		}
	}

	dashEmit := func(ev MoveEvent) {
		emit(ev)
		if m.cfg.Hub == nil {
			return
		}
		data := map[string]any{
			"transfer_id": req.TransferID,
			"machine":     req.Machine,
			"from":        strings.ToLower(m.cfg.Cluster),
			"to":          strings.ToLower(m.cfg.PeerCluster),
			"phase":       ev.Phase,
		}
		if ev.BytesSent > 0 {
			data["bytes_sent"] = ev.BytesSent
		}
		if ev.TotalBytes > 0 {
			data["total_bytes"] = ev.TotalBytes
		}
		if ev.Mbps > 0 {
			data["mbps"] = ev.Mbps
		}
		title := fmt.Sprintf("move %s [%s]", req.Machine, ev.Phase)
		detail := ev.Message
		if ev.Phase == "transfer" && ev.TotalBytes > 0 && detail == "" {
			detail = fmt.Sprintf("sent %d / %d B (%.1f Mbps)", ev.BytesSent, ev.TotalBytes, ev.Mbps)
		}
		m.cfg.Hub.PublishLocal("move_phase", title, detail, 0, data)
	}

	res, err := m.executeMove(r.Context(), req, dashEmit)
	if err != nil {
		if m.cfg.Hub != nil {
			m.cfg.Hub.PublishLocal("move_error", fmt.Sprintf("move %s failed", req.Machine), err.Error(), 0, map[string]any{
				"transfer_id": req.TransferID,
				"machine":     req.Machine,
				"from":        strings.ToLower(m.cfg.Cluster),
				"to":          strings.ToLower(m.cfg.PeerCluster),
				"phase":       "error",
				"error":       err.Error(),
			})
		}
		emit(MoveEvent{Phase: "error", Error: err.Error(), Done: true})
		return
	}
	if m.cfg.Hub != nil && res != nil {
		restoreTotalMs := res.TargetDiskMs + res.TargetCreateMs + res.StateRestoreMs + res.HealthWaitMs
		m.cfg.Hub.PublishLocal(
			"move_done",
			fmt.Sprintf("moved %s: %s -> %s", res.MachineName, res.SourceCluster, res.TargetCluster),
			fmt.Sprintf("%s -> %s · downtime %.0f ms · sha256 %s", res.SourceIP, res.TargetIP, res.DowntimeMs, res.SHA256[:12]),
			res.DowntimeMs,
			map[string]any{
				"transfer_id": res.TransferID,
				"machine":     res.MachineName,
				"from":        strings.ToLower(res.SourceCluster),
				"to":          strings.ToLower(res.TargetCluster),
				"phase":       "done",
				"source_ip":   res.SourceIP,
				"target_ip":   res.TargetIP,
				"sha256":      res.SHA256,
				"bytes_sent":  res.TransferBytes,
				"total_bytes": res.TransferBytes,
				"mbps":        res.TransferMbps,
				"point_ms":    res.PointCaptureMs,
				"quiesce_ms":  res.QuiescePackMs,
				"transfer_ms": res.TransferMs,
				"restore_ms":  restoreTotalMs,
				"cutover_ms":  res.DNSCutoverMs,
				"downtime_ms": res.DowntimeMs,
				"total_ms":    res.TotalElapsedMs,
			},
		)
	}
	emit(MoveEvent{Phase: "done", Done: true, Result: res})
}

func (m *MoveManager) executeMove(ctx context.Context, req MoveRequest, emit func(MoveEvent)) (*MoveResult, error) {
	tTotal := time.Now()

	// 1. Resolve machine on local cluster
	emit(MoveEvent{Phase: "inspect", Message: fmt.Sprintf("inspecting %s on cluster %s", req.Machine, m.cfg.Cluster)})
	listOut, err := m.vx(ctx, "machine", "list", "--json")
	if err != nil {
		return nil, err
	}
	var listResp struct {
		Machines []vxMachineJSON `json:"machines"`
	}
	if err := json.Unmarshal(listOut, &listResp); err != nil {
		return nil, fmt.Errorf("parse machine list: %w", err)
	}
	var srcID string
	for _, mc := range listResp.Machines {
		if mc.ID == req.Machine || mc.Name == req.Machine {
			srcID = mc.ID
			break
		}
	}
	if srcID == "" {
		return nil, fmt.Errorf("machine %q not found on cluster %s", req.Machine, m.cfg.Cluster)
	}

	getOut, err := m.vx(ctx, "machine", "get", srcID, "--json")
	if err != nil {
		return nil, err
	}
	var src vxMachineJSON
	if err := json.Unmarshal(getOut, &src); err != nil {
		return nil, fmt.Errorf("parse machine get: %w", err)
	}

	var bootDiskID, srcIP string
	for _, dev := range src.Shape.Devices {
		if dev.Kind == "block" && dev.Name == "boot" {
			bootDiskID = dev.Disk
		}
		if dev.Kind == "net" && dev.Network == m.cfg.LinkedNetID {
			srcIP = strings.Split(dev.Address, "/")[0]
		}
	}
	if bootDiskID == "" {
		return nil, errors.New("source machine has no boot disk")
	}

	diskOut, err := m.vx(ctx, "disk", "get", bootDiskID, "--json")
	if err != nil {
		return nil, err
	}
	var bootDisk vxDiskJSON
	if err := json.Unmarshal(diskOut, &bootDisk); err != nil {
		return nil, fmt.Errorf("parse disk get: %w", err)
	}
	if bootDisk.Says.Image == "" {
		return nil, errors.New("boot disk has no OCI image reference")
	}

	// 2. Capture Virtax safety rollback Point
	emit(MoveEvent{Phase: "point", Message: "capturing virtax safety rollback point"})
	tPoint := time.Now()
	pointName := fmt.Sprintf("cw-move-%s-%d", src.Name, time.Now().Unix())
	pntOut, err := m.vx(ctx, "machine", "capture", src.ID, "--name", pointName, "--json")
	if err != nil {
		return nil, fmt.Errorf("capture safety point: %w", err)
	}
	var pnt struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(pntOut, &pnt); err != nil {
		return nil, fmt.Errorf("parse point capture: %w", err)
	}
	if _, err := m.vx(ctx, "point", "wait", pnt.ID); err != nil {
		return nil, fmt.Errorf("wait safety point: %w", err)
	}
	pointCaptureMs := float64(time.Since(tPoint).Microseconds()) / 1000.0
	emit(MoveEvent{Phase: "point", Message: fmt.Sprintf("safety point %s ready (%.1f ms)", pnt.ID, pointCaptureMs)})

	// 3. Quiesce & pack state (downtime starts here!)
	tDowntime := time.Now()
	tPack := time.Now()
	emit(MoveEvent{Phase: "quiesce", Message: "quiescing workload and archiving state"})
	if req.QuiesceCmd != "" {
		if _, err := m.vx(ctx, "machine", "exec", src.ID, "--", "sh", "-c", req.QuiesceCmd); err != nil {
			return nil, fmt.Errorf("quiesce command: %w", err)
		}
	} else {
		_, _ = m.vx(ctx, "machine", "exec", src.ID, "--", "sh", "-c",
			"if [ -x /var/lib/state/quiesce.sh ]; then /var/lib/state/quiesce.sh; fi; sync")
	}

	var relPaths []string
	for _, p := range req.StatePaths {
		p = strings.TrimSpace(strings.TrimPrefix(p, "/"))
		if p != "" {
			relPaths = append(relPaths, p)
		}
	}
	tarCmd := fmt.Sprintf("mkdir -p /%s && tar -czf /tmp/cw-state.tar.gz -C / %s",
		relPaths[0], strings.Join(relPaths, " "))
	if _, err := m.vx(ctx, "machine", "exec", src.ID, "--", "sh", "-c", tarCmd); err != nil {
		return nil, fmt.Errorf("pack state inside source VM: %w", err)
	}

	srcDir := "/tmp/causeway-move-src"
	_ = os.MkdirAll(srcDir, 0700)
	localArchive := filepath.Join(srcDir, req.TransferID+".tar.gz")
	defer os.Remove(localArchive)

	readCmd := exec.CommandContext(ctx, m.vxPath, "machine", "fs", "read", src.ID, "/tmp/cw-state.tar.gz")
	readCmd.Env = append(os.Environ(), "VIRTAX_API="+m.apiHost, "VIRTAX_API_KEY="+m.cfg.APIKey)
	outFile, err := os.Create(localArchive)
	if err != nil {
		return nil, err
	}
	var readStderr bytes.Buffer
	readCmd.Stdout = outFile
	readCmd.Stderr = &readStderr
	if err := readCmd.Run(); err != nil {
		outFile.Close()
		return nil, fmt.Errorf("fs read state archive: %v (%s)", err, strings.TrimSpace(readStderr.String()))
	}
	outFile.Close()

	st, err := os.Stat(localArchive)
	if err != nil {
		return nil, err
	}
	totalSize := st.Size()
	archiveHash, err := fileSHA256(localArchive)
	if err != nil {
		return nil, err
	}
	quiescePackMs := float64(time.Since(tPack).Microseconds()) / 1000.0
	emit(MoveEvent{Phase: "quiesce", Message: fmt.Sprintf("archived %d B (sha256 %s...) in %.1f ms", totalSize, archiveHash[:12], quiescePackMs)})

	// 4. Resumable chunked transfer over wg0 to peer causewayd
	tTransfer := time.Now()
	initPayload := MoveInitRequest{
		TransferID:  req.TransferID,
		MachineName: src.Name,
		Image:       bootDisk.Says.Image,
		CPUs:        src.Shape.CPUs,
		MemoryBytes: src.Shape.Memory,
		Command:     src.Inside.Command,
		Args:        src.Inside.Args,
		Env:         src.Inside.Env,
		Workdir:     src.Inside.Workdir,
		User:        src.Inside.User,
		TotalSize:   totalSize,
		SHA256:      archiveHash,
	}
	initBytes, _ := json.Marshal(initPayload)
	initResp, err := m.httpc.Post(strings.TrimRight(m.cfg.PeerURL, "/")+"/move/init", "application/json", bytes.NewReader(initBytes))
	if err != nil {
		return nil, fmt.Errorf("peer move/init: %w", err)
	}
	defer initResp.Body.Close()
	if initResp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(initResp.Body)
		return nil, fmt.Errorf("peer move/init HTTP %d: %s", initResp.StatusCode, strings.TrimSpace(string(b)))
	}
	var initAns MoveInitResponse
	if err := json.NewDecoder(initResp.Body).Decode(&initAns); err != nil {
		return nil, err
	}

	resumedFrom := initAns.Offset
	offset := initAns.Offset
	if resumedFrom > 0 {
		emit(MoveEvent{Phase: "transfer", Message: fmt.Sprintf("resuming transfer from offset %d / %d B", resumedFrom, totalSize)})
	}

	f, err := os.Open(localArchive)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	buf := make([]byte, req.ChunkSize)
	for offset < totalSize {
		n, rerr := f.ReadAt(buf, offset)
		if n == 0 && rerr != nil {
			if errors.Is(rerr, io.EOF) {
				break
			}
			return nil, rerr
		}
		chunk := buf[:n]
		sum := sha256.Sum256(chunk)
		chunkHash := hex.EncodeToString(sum[:])

		var putErr error
		for attempt := 0; attempt < 3; attempt++ {
			url := fmt.Sprintf("%s/move/chunk?id=%s&offset=%d",
				strings.TrimRight(m.cfg.PeerURL, "/"), req.TransferID, offset)
			hreq, _ := http.NewRequestWithContext(ctx, http.MethodPut, url, bytes.NewReader(chunk))
			hreq.Header.Set("X-Chunk-SHA256", chunkHash)
			resp, err := m.httpc.Do(hreq)
			if err != nil {
				putErr = err
				time.Sleep(150 * time.Millisecond)
				continue
			}
			body, _ := io.ReadAll(resp.Body)
			resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				putErr = fmt.Errorf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
				time.Sleep(150 * time.Millisecond)
				continue
			}
			var ans MoveChunkResponse
			if err := json.Unmarshal(body, &ans); err == nil && ans.Offset > offset {
				offset = ans.Offset
			} else {
				offset += int64(n)
			}
			putErr = nil
			break
		}
		if putErr != nil {
			return nil, fmt.Errorf("transfer chunk at %d failed: %w", offset, putErr)
		}
		elapsedSec := time.Since(tTransfer).Seconds()
		mbps := 0.0
		if elapsedSec > 0 {
			mbps = float64(offset-resumedFrom) * 8 / (elapsedSec * 1e6)
		}
		emit(MoveEvent{
			Phase:      "transfer",
			BytesSent:  offset,
			TotalBytes: totalSize,
			Mbps:       mbps,
		})
	}
	transferMs := float64(time.Since(tTransfer).Microseconds()) / 1000.0
	transferMbps := 0.0
	if transferMs > 0 {
		transferMbps = float64(totalSize-resumedFrom) * 8 / (transferMs * 1000.0)
	}

	// 5. Commit & restore on target cluster
	emit(MoveEvent{Phase: "restore", Message: fmt.Sprintf("provisioning %s on cluster %s and restoring state", src.Name, m.cfg.PeerCluster)})
	commitPayload, _ := json.Marshal(MoveCommitRequest{
		TransferID: req.TransferID,
		SHA256:     archiveHash,
		HealthPort: req.HealthPort,
	})
	commitResp, err := m.httpc.Post(strings.TrimRight(m.cfg.PeerURL, "/")+"/move/commit", "application/json", bytes.NewReader(commitPayload))
	if err != nil {
		return nil, fmt.Errorf("peer move/commit: %w", err)
	}
	defer commitResp.Body.Close()
	if commitResp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(commitResp.Body)
		return nil, fmt.Errorf("peer move/commit HTTP %d: %s", commitResp.StatusCode, strings.TrimSpace(string(b)))
	}
	var commitAns MoveCommitResponse
	if err := json.NewDecoder(commitResp.Body).Decode(&commitAns); err != nil {
		return nil, err
	}

	// 6. Cut over roaming DNS immediately while target is live & healthy
	tCut := time.Now()
	emit(MoveEvent{Phase: "cutover", Message: fmt.Sprintf("target live at %s (%s); cutting over %s.causeway", commitAns.IP, commitAns.MachineID, src.Name)})
	if !req.KeepSource {
		m.cfg.Store.RemoveLocal(src.ID)
		if m.cfg.Syncer != nil {
			m.cfg.Syncer.TriggerPush()
		}
	}

	// Wait until local RecordStore resolves <name>.causeway -> commitAns.IP
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if ip, _, ok := m.cfg.Store.LookupRoaming(src.Name); ok && ip == commitAns.IP {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	dnsCutoverMs := float64(time.Since(tCut).Microseconds()) / 1000.0
	downtimeMs := float64(time.Since(tDowntime).Microseconds()) / 1000.0

	// 7. Clean up source VM after service & DNS are already live on target
	if !req.KeepSource {
		_, _ = m.vx(ctx, "machine", "stop", src.ID)
		_, _ = m.vx(ctx, "machine", "wait", src.ID, "stopped")
		if _, err := m.vx(ctx, "machine", "remove", src.ID, "--disks", "all"); err != nil {
			log.Printf("move: warning removing source %s: %v", src.ID, err)
		}
		if !req.KeepPoint && pnt.ID != "" {
			_, _ = m.vx(ctx, "point", "remove", pnt.ID)
		}
		if m.cfg.FullResync != nil {
			_ = m.cfg.FullResync()
		}
		if m.cfg.Syncer != nil {
			m.cfg.Syncer.TriggerPush()
		}
	}
	totalElapsedMs := float64(time.Since(tTotal).Microseconds()) / 1000.0

	return &MoveResult{
		MachineName:    src.Name,
		SourceCluster:  m.cfg.Cluster,
		TargetCluster:  m.cfg.PeerCluster,
		SourceID:       src.ID,
		SourceIP:       srcIP,
		TargetID:       commitAns.MachineID,
		TargetIP:       commitAns.IP,
		RoamingName:    src.Name + ".causeway",
		RollbackPoint:  pnt.ID,
		Image:          bootDisk.Says.Image,
		TransferID:     req.TransferID,
		TransferBytes:  totalSize,
		ResumedFrom:    resumedFrom,
		SHA256:         archiveHash,
		PointCaptureMs: pointCaptureMs,
		QuiescePackMs:  quiescePackMs,
		TransferMs:     transferMs,
		TransferMbps:   transferMbps,
		TargetDiskMs:   commitAns.TargetDiskMs,
		TargetCreateMs: commitAns.TargetCreateMs,
		StateRestoreMs: commitAns.StateRestoreMs,
		HealthWaitMs:   commitAns.HealthWaitMs,
		DNSCutoverMs:   dnsCutoverMs,
		DowntimeMs:     downtimeMs,
		TotalElapsedMs: totalElapsedMs,
	}, nil
}

func fileSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func runMoveCLI(args []string) {
	// Support both "causeway move <machine> --to <cluster>" and "causeway move --to <cluster> <machine>"
	var machine string
	var flagArgs []string
	for i := 0; i < len(args); i++ {
		if !strings.HasPrefix(args[i], "-") && machine == "" {
			machine = args[i]
			continue
		}
		flagArgs = append(flagArgs, args[i])
	}

	fs := flag.NewFlagSet("move", flag.ExitOnError)
	addr := fs.String("addr", "http://127.0.0.1:7454", "causewayd local control address")
	to := fs.String("to", "", "target cluster name (e.g. a or fra)")
	statePath := fs.String("state-path", "/var/lib/state", "comma-separated paths inside VM to migrate")
	quiesceCmd := fs.String("quiesce-cmd", "", "optional command inside source VM to flush state before packing")
	healthPort := fs.Int("health-port", 0, "optional TCP port to wait for on target VM before cutover")
	transferID := fs.String("transfer-id", "", "optional transfer ID (reuse to resume an interrupted move)")
	chunkSize := fs.Int64("chunk-size", 1<<20, "chunk size in bytes for resumable wg0 transfer")
	keepSource := fs.Bool("keep-source", false, "keep source VM after target is live")
	noKeepPoint := fs.Bool("no-keep-point", false, "delete source virtax rollback point after move")
	asJSON := fs.Bool("json", false, "print final result as JSON")
	_ = fs.Parse(flagArgs)

	if machine == "" && fs.NArg() > 0 {
		machine = fs.Arg(0)
	}
	if machine == "" {
		fmt.Fprintf(os.Stderr, "usage: causeway move <machine> --to <cluster> [--state-path=/var/lib/state] [--health-port=8080]\n")
		os.Exit(2)
	}

	var paths []string
	for _, p := range strings.Split(*statePath, ",") {
		if s := strings.TrimSpace(p); s != "" {
			paths = append(paths, s)
		}
	}

	reqBody, _ := json.Marshal(MoveRequest{
		Machine:    machine,
		To:         *to,
		StatePaths: paths,
		QuiesceCmd: *quiesceCmd,
		HealthPort: *healthPort,
		TransferID: *transferID,
		ChunkSize:  *chunkSize,
		KeepSource: *keepSource,
		KeepPoint:  !*noKeepPoint,
	})

	client := &http.Client{Timeout: 15 * time.Minute}
	resp, err := client.Post(strings.TrimRight(*addr, "/")+"/move", "application/json", bytes.NewReader(reqBody))
	if err != nil {
		fmt.Fprintf(os.Stderr, "error contacting causewayd: %v\n", err)
		os.Exit(1)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(resp.Body)
		fmt.Fprintf(os.Stderr, "HTTP %d: %s\n", resp.StatusCode, strings.TrimSpace(string(b)))
		os.Exit(1)
	}

	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for sc.Scan() {
		var ev MoveEvent
		if err := json.Unmarshal(sc.Bytes(), &ev); err != nil {
			continue
		}
		if ev.Error != "" {
			fmt.Fprintf(os.Stderr, "\nMOVE FAILED: %s\n", ev.Error)
			os.Exit(1)
		}
		if ev.Phase == "transfer" && ev.TotalBytes > 0 {
			pct := float64(ev.BytesSent) * 100 / float64(ev.TotalBytes)
			if !*asJSON {
				fmt.Printf("  [transfer] %5.1f%% (%d / %d B) @ %.1f Mbps\n", pct, ev.BytesSent, ev.TotalBytes, ev.Mbps)
			}
			continue
		}
		if ev.Message != "" && !*asJSON {
			fmt.Printf("  [%s] %s\n", ev.Phase, ev.Message)
		}
		if ev.Done && ev.Result != nil {
			if *asJSON {
				out, _ := json.MarshalIndent(ev.Result, "", "  ")
				fmt.Println(string(out))
				return
			}
			r := ev.Result
			fmt.Printf("\n=== Causeway Move Complete ===\n")
			fmt.Printf("Machine:        %s (%s -> %s)\n", r.MachineName, r.SourceCluster, r.TargetCluster)
			fmt.Printf("Source:         %s (%s)  [rollback point: %s]\n", r.SourceID, r.SourceIP, r.RollbackPoint)
			fmt.Printf("Target:         %s (%s)\n", r.TargetID, r.TargetIP)
			fmt.Printf("Roaming DNS:    %s -> %s\n", r.RoamingName, r.TargetIP)
			fmt.Printf("State transfer: %d B (resumed from %d B), sha256=%s\n", r.TransferBytes, r.ResumedFrom, r.SHA256)
			fmt.Printf("Timings:\n")
			fmt.Printf("  point capture:  %7.1f ms\n", r.PointCaptureMs)
			fmt.Printf("  quiesce + pack: %7.1f ms\n", r.QuiescePackMs)
			fmt.Printf("  wg0 transfer:   %7.1f ms (%.1f Mbps)\n", r.TransferMs, r.TransferMbps)
			fmt.Printf("  target disk:    %7.1f ms\n", r.TargetDiskMs)
			fmt.Printf("  target create:  %7.1f ms\n", r.TargetCreateMs)
			fmt.Printf("  state restore:  %7.1f ms\n", r.StateRestoreMs)
			if r.HealthWaitMs > 0 {
				fmt.Printf("  health ready:   %7.1f ms\n", r.HealthWaitMs)
			}
			fmt.Printf("  dns cutover:    %7.1f ms\n", r.DNSCutoverMs)
			fmt.Printf("  TOTAL DOWNTIME: %7.1f ms\n", r.DowntimeMs)
			fmt.Printf("  TOTAL ELAPSED:  %7.1f ms\n", r.TotalElapsedMs)
		}
	}
}
