package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

func parseKVConfig(path string) (map[string]string, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	cfg := make(map[string]string)
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		k = strings.TrimSpace(k)
		v = strings.TrimSpace(v)
		if len(v) >= 2 && ((v[0] == '"' && v[len(v)-1] == '"') || (v[0] == '\'' && v[len(v)-1] == '\'')) {
			v = v[1 : len(v)-1]
		}
		cfg[k] = v
	}
	return cfg, sc.Err()
}

func cfgGet(m map[string]string, key, def string) string {
	if v := strings.TrimSpace(m[key]); v != "" {
		return v
	}
	return def
}

func runCmd(name string, args ...string) (string, error) {
	out, err := exec.Command(name, args...).CombinedOutput()
	if err != nil {
		return string(out), fmt.Errorf("%s %s: %v (%s)", name, strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return string(out), nil
}

func detectVirtaxGW(dev string) string {
	out, err := exec.Command("ip", "-4", "-o", "addr", "show", "dev", dev).Output()
	if err != nil {
		return ""
	}
	fields := strings.Fields(string(out))
	for i, f := range fields {
		if f == "inet" && i+1 < len(fields) {
			return strings.Split(fields[i+1], "/")[0]
		}
	}
	return ""
}

func detectUnderlayMTU(peerEndpoint string) (int, error) {
	var out []byte
	var err error
	if peerEndpoint != "" {
		host, _, splitErr := net.SplitHostPort(peerEndpoint)
		if splitErr != nil {
			host = peerEndpoint
		}
		ips, lerr := net.LookupIP(host)
		if lerr != nil || len(ips) == 0 {
			return 0, fmt.Errorf("resolve %s: %v", host, lerr)
		}
		var v4 string
		for _, ip := range ips {
			if ip4 := ip.To4(); ip4 != nil {
				v4 = ip4.String()
				break
			}
		}
		if v4 == "" {
			return 0, fmt.Errorf("no IPv4 address for %s", host)
		}
		out, err = exec.Command("ip", "-4", "route", "get", v4).Output()
	} else {
		out, err = exec.Command("ip", "-4", "route", "show", "default").Output()
	}
	if err != nil {
		return 0, err
	}
	re := regexp.MustCompile(`dev\s+(\S+)`)
	m := re.FindStringSubmatch(string(out))
	if len(m) < 2 {
		return 0, fmt.Errorf("cannot detect underlay dev from %q", string(out))
	}
	b, err := os.ReadFile(fmt.Sprintf("/sys/class/net/%s/mtu", m[1]))
	if err != nil {
		return 0, err
	}
	return strconv.Atoi(strings.TrimSpace(string(b)))
}

func readExistingNftSet(setName string) []string {
	out, err := exec.Command("nft", "-j", "list", "set", "inet", "causeway", setName).Output()
	if err != nil {
		return nil
	}
	var doc struct {
		Nftables []struct {
			Set *struct {
				Elem []any `json:"elem"`
			} `json:"set"`
		} `json:"nftables"`
	}
	if json.Unmarshal(out, &doc) != nil {
		return nil
	}
	var ips []string
	for _, item := range doc.Nftables {
		if item.Set != nil {
			for _, e := range item.Set.Elem {
				if s, ok := e.(string); ok {
					ips = append(ips, s)
				}
			}
		}
	}
	return ips
}

func runUpCLI(args []string) {
	if len(args) < 1 || args[0] == "-h" || args[0] == "--help" {
		fmt.Fprintf(os.Stderr, "usage: sudo causeway up <config-file>\n")
		os.Exit(2)
	}
	if os.Geteuid() != 0 {
		fmt.Fprintf(os.Stderr, "error: causeway up must be run as root (try sudo causeway up %s)\n", args[0])
		os.Exit(1)
	}
	cfgPath := args[0]
	cfg, err := parseKVConfig(cfgPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error reading config %s: %v\n", cfgPath, err)
		os.Exit(1)
	}

	reqKeys := []string{"CLUSTER", "PEER_CLUSTER", "REMOTE_CIDR", "WG_LOCAL_IP", "WG_PEER_IP", "PEER_PUBKEY", "VIRTAX_API", "VIRTAX_API_KEY_FILE"}
	for _, k := range reqKeys {
		if cfgGet(cfg, k, "") == "" {
			fmt.Fprintf(os.Stderr, "error: missing required config key %s in %s\n", k, cfgPath)
			os.Exit(1)
		}
	}

	cluster := cfgGet(cfg, "CLUSTER", "")
	peerCluster := cfgGet(cfg, "PEER_CLUSTER", "")
	remoteCIDR := cfgGet(cfg, "REMOTE_CIDR", "")
	wgIface := cfgGet(cfg, "WG_IFACE", "wg0")
	wgLocalRaw := cfgGet(cfg, "WG_LOCAL_IP", "")
	wgLocalCIDR := wgLocalRaw
	if !strings.Contains(wgLocalCIDR, "/") {
		wgLocalCIDR += "/30"
	}
	wgLocalPlain := strings.Split(wgLocalCIDR, "/")[0]
	wgPeerIP := strings.Split(cfgGet(cfg, "WG_PEER_IP", ""), "/")[0]
	wgPort := cfgGet(cfg, "WG_PORT", "51820")
	wgKeyFile := cfgGet(cfg, "WG_KEY_FILE", "/etc/wireguard/causeway.key")
	peerPubKey := cfgGet(cfg, "PEER_PUBKEY", "")
	peerEndpoint := cfgGet(cfg, "PEER_ENDPOINT", "")
	relayEndpoint := cfgGet(cfg, "RELAY_ENDPOINT", "")
	linkedNet := cfgGet(cfg, "LINKED_NETWORK", "cw-link")
	virtaxAPI := cfgGet(cfg, "VIRTAX_API", "")
	virtaxAPIKeyFile := cfgGet(cfg, "VIRTAX_API_KEY_FILE", "")
	virtaxDev := cfgGet(cfg, "VIRTAX_DEV", "virtax-net0")
	dnsPort := cfgGet(cfg, "DNS_PORT", "5353")
	syncPort := cfgGet(cfg, "SYNC_PORT", "7453")
	controlListen := cfgGet(cfg, "CONTROL_LISTEN", "127.0.0.1:7454")
	probeInterval := cfgGet(cfg, "PROBE_INTERVAL", "150ms")
	probeTimeout := cfgGet(cfg, "PROBE_TIMEOUT", "100ms")
	failoverThreshold := cfgGet(cfg, "FAILOVER_THRESHOLD", "3")
	failbackInterval := cfgGet(cfg, "FAILBACK_INTERVAL", "10s")

	localDNSIP := cfgGet(cfg, "LOCAL_DNS_IP", "")
	if localDNSIP == "" {
		localDNSIP = detectVirtaxGW(virtaxDev)
	}
	if localDNSIP == "" {
		fmt.Fprintf(os.Stderr, "error: LOCAL_DNS_IP unset and could not detect IP on %s\n", virtaxDev)
		os.Exit(1)
	}

	for _, bin := range []string{"wg", "nft", "ip", "systemctl"} {
		if _, err := exec.LookPath(bin); err != nil {
			fmt.Fprintf(os.Stderr, "error: required tool %q not found in PATH\n", bin)
			os.Exit(1)
		}
	}

	// 1. Ensure WireGuard key exists (preserve existing key)
	_ = os.MkdirAll(filepath.Dir(wgKeyFile), 0o700)
	_ = os.MkdirAll("/etc/causeway", 0o700)
	if st, err := os.Stat(wgKeyFile); err != nil || st.Size() == 0 {
		out, err := runCmd("wg", "genkey")
		if err != nil {
			fmt.Fprintf(os.Stderr, "error generating wg key: %v\n", err)
			os.Exit(1)
		}
		if err := os.WriteFile(wgKeyFile, []byte(out), 0o600); err != nil {
			fmt.Fprintf(os.Stderr, "error writing %s: %v\n", wgKeyFile, err)
			os.Exit(1)
		}
		fmt.Printf("[causeway up] generated new WireGuard key at %s\n", wgKeyFile)
	}

	// 2. Compute MTU and MSS
	underlayMTU := 0
	if v := cfgGet(cfg, "UNDERLAY_MTU", ""); v != "" {
		underlayMTU, _ = strconv.Atoi(v)
	}
	if underlayMTU <= 0 {
		var err error
		underlayMTU, err = detectUnderlayMTU(peerEndpoint)
		if err != nil {
			underlayMTU = 1460
		}
	}
	wgMTU := ((underlayMTU - 60) / 16) * 16
	if v := cfgGet(cfg, "WG_MTU", ""); v != "" {
		if parsed, err := strconv.Atoi(v); err == nil && parsed > 0 {
			wgMTU = parsed
		}
	}
	if wgMTU > 1450 {
		wgMTU = 1450
	}
	mss := ((underlayMTU-60)/16)*16 - 40
	if mss > wgMTU-40 {
		mss = wgMTU - 40
	}

	// 3. Atomic nftables rules (preserving any existing linked set elements for zero-blip idempotency)
	localElems := readExistingNftSet("linked_local")
	remoteElems := readExistingNftSet("linked_remote")
	elemLine := func(ips []string) string {
		if len(ips) == 0 {
			return ""
		}
		return fmt.Sprintf("    elements = { %s }\n", strings.Join(ips, ", "))
	}

	nftRules := fmt.Sprintf(`table inet causeway {}
delete table inet causeway
table inet causeway {
  counter blocked_out {}
  counter blocked_in {}
  set linked_local {
    type ipv4_addr
%s  }
  set linked_remote {
    type ipv4_addr
%s  }
  chain forward {
    type filter hook forward priority filter - 10; policy accept;
    oifname "%s" tcp flags syn tcp option maxseg size > %d tcp option maxseg size set %d
    iifname "%s" tcp flags syn tcp option maxseg size > %d tcp option maxseg size set %d
    iifname "%s" oifname "%s" ip saddr @linked_local ip daddr @linked_remote accept
    iifname "%s" oifname "%s" ip saddr @linked_remote ip daddr @linked_local accept
    oifname "%s" counter name blocked_out drop
    iifname "%s" counter name blocked_in drop
  }
  chain input {
    type filter hook input priority filter - 10; policy accept;
    iifname "%s" ip saddr %s ip daddr %s ct state established,related accept
    iifname "%s" ip saddr %s ip daddr %s tcp dport %s accept
    iifname "%s" counter name blocked_in drop
  }
  chain dns_dnat {
    type nat hook prerouting priority dstnat - 10; policy accept;
    iifname "%s" ip saddr @linked_local ip daddr %s udp dport 53 dnat ip to %s:%s
    iifname "%s" ip saddr @linked_local ip daddr %s tcp dport 53 dnat ip to %s:%s
  }
}
`, elemLine(localElems), elemLine(remoteElems),
		wgIface, mss, mss, wgIface, mss, mss,
		virtaxDev, wgIface, wgIface, virtaxDev,
		wgIface, wgIface,
		wgIface, wgPeerIP, wgLocalPlain,
		wgIface, wgPeerIP, wgLocalPlain, syncPort,
		wgIface,
		virtaxDev, localDNSIP, localDNSIP, dnsPort,
		virtaxDev, localDNSIP, localDNSIP, dnsPort,
	)

	rulesPath := "/etc/causeway/rules.nft"
	if err := os.WriteFile(rulesPath, []byte(nftRules), 0o600); err != nil {
		fmt.Fprintf(os.Stderr, "error writing %s: %v\n", rulesPath, err)
		os.Exit(1)
	}
	if _, err := runCmd("nft", "-f", rulesPath); err != nil {
		fmt.Fprintf(os.Stderr, "error loading nft rules: %v\n", err)
		os.Exit(1)
	}
	_ = os.WriteFile("/etc/causeway/peer-block", []byte(remoteCIDR+"\n"), 0o644)

	// 4. Enable IP forwarding and install fail-closed blackhole route BEFORE wg0
	_, _ = runCmd("sysctl", "-qw", "net.ipv4.ip_forward=1")
	if _, err := runCmd("ip", "-4", "route", "replace", "blackhole", remoteCIDR, "metric", "42760"); err != nil {
		fmt.Fprintf(os.Stderr, "error installing blackhole route: %v\n", err)
		os.Exit(1)
	}

	// 5. Configure wg0 idempotently
	if exec.Command("ip", "link", "show", wgIface).Run() != nil {
		if _, err := runCmd("ip", "link", "add", wgIface, "type", "wireguard"); err != nil {
			fmt.Fprintf(os.Stderr, "error creating %s: %v\n", wgIface, err)
			os.Exit(1)
		}
	}
	_, _ = runCmd("ip", "link", "set", wgIface, "mtu", strconv.Itoa(wgMTU))
	wgArgs := []string{
		"set", wgIface,
		"private-key", wgKeyFile,
		"listen-port", wgPort,
		"peer", peerPubKey,
		"allowed-ips", fmt.Sprintf("%s,%s/32", remoteCIDR, wgPeerIP),
	}
	if peerEndpoint != "" {
		wgArgs = append(wgArgs, "endpoint", peerEndpoint, "persistent-keepalive", "25")
	}
	if _, err := runCmd("wg", wgArgs...); err != nil {
		fmt.Fprintf(os.Stderr, "error configuring wg0: %v\n", err)
		os.Exit(1)
	}
	_, _ = runCmd("ip", "-4", "addr", "replace", wgLocalCIDR, "dev", wgIface)
	if _, err := runCmd("ip", "link", "set", wgIface, "up"); err != nil {
		fmt.Fprintf(os.Stderr, "error bringing up %s: %v\n", wgIface, err)
		os.Exit(1)
	}
	if _, err := runCmd("ip", "-4", "route", "replace", remoteCIDR, "dev", wgIface, "metric", "100"); err != nil {
		fmt.Fprintf(os.Stderr, "error adding route %s -> %s: %v\n", remoteCIDR, wgIface, err)
		os.Exit(1)
	}

	// 6. Write systemd unit and start/restart causewayd
	binPath := "/usr/local/bin/causewayd"
	if _, err := os.Stat(binPath); err != nil {
		if exe, eerr := os.Executable(); eerr == nil {
			binPath = exe
		}
	}
	execArgs := []string{
		binPath,
		"--cluster=" + cluster,
		"--peer-cluster=" + peerCluster,
		"--api=" + virtaxAPI,
		"--api-key-file=" + virtaxAPIKeyFile,
		"--network=" + linkedNet,
		"--dns-listen=" + localDNSIP + ":" + dnsPort,
		"--sync-listen=" + wgLocalPlain + ":" + syncPort,
		"--peer-sync=http://" + wgPeerIP + ":" + syncPort,
		"--control-listen=" + controlListen,
		"--nft-sync=true",
		"--wg-iface=" + wgIface,
		"--wg-peer=" + peerPubKey,
	}
	if peerEndpoint != "" && relayEndpoint != "" {
		execArgs = append(execArgs,
			"--direct-endpoint="+peerEndpoint,
			"--relay-endpoint="+relayEndpoint,
			"--probe-interval="+probeInterval,
			"--probe-timeout="+probeTimeout,
			"--failover-threshold="+failoverThreshold,
			"--failback-interval="+failbackInterval,
		)
	}

	unit := fmt.Sprintf(`[Unit]
Description=Causeway cross-cluster DNS, sync, and path failover daemon
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
ExecStart=%s
Restart=always
RestartSec=1

[Install]
WantedBy=multi-user.target
`, strings.Join(execArgs, " "))

	unitPath := "/etc/systemd/system/causewayd.service"
	if err := os.WriteFile(unitPath, []byte(unit), 0o644); err != nil {
		fmt.Fprintf(os.Stderr, "error writing %s: %v\n", unitPath, err)
		os.Exit(1)
	}
	if _, err := runCmd("systemctl", "daemon-reload"); err != nil {
		fmt.Fprintf(os.Stderr, "systemctl daemon-reload failed: %v\n", err)
		os.Exit(1)
	}
	if _, err := runCmd("systemctl", "enable", "causewayd"); err != nil {
		fmt.Fprintf(os.Stderr, "systemctl enable failed: %v\n", err)
		os.Exit(1)
	}
	if _, err := runCmd("systemctl", "restart", "causewayd"); err != nil {
		fmt.Fprintf(os.Stderr, "systemctl restart failed: %v\n", err)
		os.Exit(1)
	}

	fmt.Printf("[causeway up] cluster=%s peer=%s wg=%s (mtu=%d mss=%d) remote=%s\n",
		cluster, peerCluster, wgIface, wgMTU, mss, remoteCIDR)

	// 7. Wait for causewayd /status to come up
	statusURL := "http://" + controlListen + "/status"
	c := &http.Client{Timeout: 1 * time.Second}
	ready := false
	for i := 0; i < 25; i++ {
		resp, err := c.Get(statusURL)
		if err == nil {
			resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				ready = true
				break
			}
		}
		time.Sleep(200 * time.Millisecond)
	}
	if !ready {
		fmt.Fprintf(os.Stderr, "warning: causewayd did not respond on %s within 5s (check journalctl -u causewayd)\n", statusURL)
		os.Exit(1)
	}
	runStatusCLI([]string{"--addr=http://" + controlListen})
}
