package main

import (
	"bufio"
	"log"
	"net"
	"os"
	"strings"
	"time"

	"github.com/miekg/dns"
)

type DNSServer struct {
	store     *RecordStore
	upstreams []string
	udpClient *dns.Client
	tcpClient *dns.Client
}

func detectUpstreams(flagVal string) []string {
	if flagVal != "" {
		var out []string
		for _, p := range strings.Split(flagVal, ",") {
			p = strings.TrimSpace(p)
			if p == "" {
				continue
			}
			if !strings.Contains(p, ":") {
				p = p + ":53"
			}
			out = append(out, p)
		}
		if len(out) > 0 {
			return out
		}
	}
	for _, path := range []string{"/run/systemd/resolve/resolv.conf", "/etc/resolv.conf"} {
		f, err := os.Open(path)
		if err != nil {
			continue
		}
		var found []string
		sc := bufio.NewScanner(f)
		for sc.Scan() {
			line := strings.TrimSpace(sc.Text())
			if strings.HasPrefix(line, "nameserver ") {
				ip := strings.TrimSpace(strings.TrimPrefix(line, "nameserver "))
				if net.ParseIP(ip) != nil {
					found = append(found, net.JoinHostPort(ip, "53"))
				}
			}
		}
		f.Close()
		if len(found) > 0 {
			return found
		}
	}
	return []string{"1.1.1.1:53", "8.8.8.8:53"}
}

func NewDNSServer(store *RecordStore, upstreams []string) *DNSServer {
	return &DNSServer{
		store:     store,
		upstreams: upstreams,
		udpClient: &dns.Client{Net: "udp", Timeout: 2 * time.Second},
		tcpClient: &dns.Client{Net: "tcp", Timeout: 3 * time.Second},
	}
}

func (d *DNSServer) ServeDNS(w dns.ResponseWriter, r *dns.Msg) {
	if len(r.Question) == 1 && r.Question[0].Qclass == dns.ClassINET {
		q := r.Question[0]
		qname := strings.ToLower(strings.TrimSuffix(q.Name, "."))

		// 1. Handle *.causeway
		if strings.HasSuffix(qname, ".causeway") || qname == "causeway" {
			resp := new(dns.Msg)
			resp.SetReply(r)
			resp.Authoritative = true
			resp.RecursionAvailable = true

			parts := strings.Split(qname, ".")
			// 3-label: <name>.<cluster>.causeway (TTL 5s)
			if len(parts) == 3 && parts[2] == "causeway" {
				if ip, ok := d.store.Lookup(parts[1], parts[0]); ok {
					if q.Qtype == dns.TypeA || q.Qtype == dns.TypeANY {
						if parsed := net.ParseIP(ip).To4(); parsed != nil {
							resp.Answer = append(resp.Answer, &dns.A{
								Hdr: dns.RR_Header{
									Name:   q.Name,
									Rrtype: dns.TypeA,
									Class:  dns.ClassINET,
									Ttl:    5,
								},
								A: parsed,
							})
						}
					}
					_ = w.WriteMsg(resp)
					return
				}
			}
			// 2-label roaming name: <name>.causeway (TTL 1s, follows VM across clouds)
			if len(parts) == 2 && parts[1] == "causeway" {
				if ip, _, ok := d.store.LookupRoaming(parts[0]); ok {
					if q.Qtype == dns.TypeA || q.Qtype == dns.TypeANY {
						if parsed := net.ParseIP(ip).To4(); parsed != nil {
							resp.Answer = append(resp.Answer, &dns.A{
								Hdr: dns.RR_Header{
									Name:   q.Name,
									Rrtype: dns.TypeA,
									Class:  dns.ClassINET,
									Ttl:    1,
								},
								A: parsed,
							})
						}
					}
					_ = w.WriteMsg(resp)
					return
				}
			}
			resp.SetRcode(r, dns.RcodeNameError)
			_ = w.WriteMsg(resp)
			return
		}

		// 2. Handle bare local linked machine names (e.g. cw-1)
		if !strings.Contains(qname, ".") {
			if ip, ok := d.store.LookupLocalShort(qname); ok {
				resp := new(dns.Msg)
				resp.SetReply(r)
				resp.Authoritative = true
				resp.RecursionAvailable = true
				if q.Qtype == dns.TypeA || q.Qtype == dns.TypeANY {
					if parsed := net.ParseIP(ip).To4(); parsed != nil {
						resp.Answer = append(resp.Answer, &dns.A{
							Hdr: dns.RR_Header{
								Name:   q.Name,
								Rrtype: dns.TypeA,
								Class:  dns.ClassINET,
								Ttl:    5,
							},
							A: parsed,
						})
					}
				}
				_ = w.WriteMsg(resp)
				return
			}
		}
	}

	// 3. Forward everything else upstream
	isTCP := strings.HasPrefix(w.LocalAddr().Network(), "tcp")
	client := d.udpClient
	if isTCP {
		client = d.tcpClient
	}
	for _, up := range d.upstreams {
		resp, _, err := client.Exchange(r, up)
		if err == nil && resp != nil {
			_ = w.WriteMsg(resp)
			return
		}
		if err != nil {
			log.Printf("upstream %s error for %s: %v", up, r.Question[0].Name, err)
		}
	}
	fail := new(dns.Msg)
	fail.SetRcode(r, dns.RcodeServerFailure)
	_ = w.WriteMsg(fail)
}
