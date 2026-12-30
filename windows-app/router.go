package main

// Finding the home router, so PC Power can say whether a home VPN can work and show the steps
// for that router. Everything here stays on the home network: PC Power only talks to the router
// itself (its web page and UPnP), never to anything on the internet, and never signs in to it.

import (
	"bufio"
	"bytes"
	"context"
	"encoding/xml"
	"fmt"
	"html"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"
)

type RouterInfo struct {
	Gateway  string   `json:"gateway"`            // the router's address on the home network
	Brand    string   `json:"brand"`              // e.g. "Cudy", empty when unknown
	Model    string   `json:"model"`              // e.g. "WR1300 V4.0"
	Firmware string   `json:"firmware"`           // e.g. "2.5.41"
	WanIP    string   `json:"wanIP"`              // the router's internet-side address, from UPnP
	Nat      string   `json:"nat"`                // ok, cgnat, double, unknown
	VPN      string   `json:"vpn"`                // wireguard, some, openvpn, no, unknown
	Steps    []string `json:"steps"`              // what to do on this router
	Note     string   `json:"note,omitempty"`     // a caveat for this brand
	OpenURL  string   `json:"openUrl"`            // the router page to open first
	Endpoint []string `json:"endpoint,omitempty"` // problems with the address in saved VPN profiles
	Checked  string   `json:"checked"`
}

type routerBrand struct {
	Key, Name string
	Match     []string // lower-case words seen on the router's page or in UPnP
	VPN       string
	Path      string // the router's VPN page, if known
	Steps     []string
	Note      string
}

const stepsTail = "Download that client's file on this PC. PC Power notices it in your Downloads and asks to add it."

var routerBrands = []routerBrand{
	{Key: "cudy", Name: "Cudy", Match: []string{"cudy"}, VPN: "wireguard", Path: "/cgi-bin/luci/admin/setup?active=mvpn",
		Steps: []string{
			"Sign in to the router (the password is on the sticker under it, unless you changed it).",
			"Open VPN, choose WireGuard and set it to Server. Turn it on.",
			"Set Client Access to Local Network.",
			"Add a client and name it after your phone.",
			stepsTail,
		}},
	{Key: "tplink", Name: "TP-Link", Match: []string{"tp-link", "tplink", "tp link"}, VPN: "some",
		Steps: []string{
			"Sign in to the router, or open the TP-Link Tether app.",
			"Go to Advanced, VPN Server, WireGuard. If there is no WireGuard there, this model cannot run it.",
			"Turn the WireGuard server on and add an account for your phone.",
			"Export or download the account's file. " + stepsTail,
		},
		Note: "Only newer TP-Link models have a WireGuard server."},
	{Key: "asus", Name: "ASUS", Match: []string{"asus", "asuswrt"}, VPN: "some",
		Steps: []string{
			"Sign in to the router.",
			"Go to VPN, VPN Server, WireGuard VPN, and turn it on.",
			"Add a client for your phone and export its file.",
			stepsTail,
		},
		Note: "ASUS routers have WireGuard on firmware 3.0.0.4.388 or newer."},
	{Key: "glinet", Name: "GL.iNet", Match: []string{"gl.inet", "glinet", "gl-inet"}, VPN: "wireguard",
		Steps: []string{
			"Sign in to the router.",
			"Go to VPN, WireGuard Server, and start it.",
			"Under Profiles, add a profile for your phone and download it.",
			stepsTail,
		}},
	{Key: "fritz", Name: "FRITZ!Box", Match: []string{"fritz", "avm"}, VPN: "wireguard",
		Steps: []string{
			"Sign in to the FRITZ!Box.",
			"Go to Internet, Permit Access, VPN (WireGuard), and add a connection.",
			"Choose to connect a single device and download the file it offers.",
			stepsTail,
		},
		Note: "Needs FRITZ!OS 7.50 or newer."},
	{Key: "mikrotik", Name: "MikroTik", Match: []string{"mikrotik", "routeros"}, VPN: "wireguard",
		Steps: []string{
			"On RouterOS 7, add a WireGuard interface and a peer for your phone.",
			"Allow the WireGuard port through the firewall from the internet.",
			"Write the phone's WireGuard file and save it on this PC. PC Power notices it in your Downloads and asks to add it.",
		},
		Note: "MikroTik has no one-click VPN: this is for people who manage RouterOS already."},
	{Key: "openwrt", Name: "OpenWrt", Match: []string{"openwrt", "luci"}, VPN: "wireguard",
		Steps: []string{
			"Install the luci-proto-wireguard package if it is missing.",
			"Add a WireGuard interface, a peer for your phone, and allow its port from the internet.",
			"Save the phone's WireGuard file on this PC. PC Power notices it in your Downloads and asks to add it.",
		}},
	{Key: "netgear", Name: "Netgear", Match: []string{"netgear"}, VPN: "openvpn"},
	{Key: "dlink", Name: "D-Link", Match: []string{"d-link", "dlink"}, VPN: "unknown"},
	{Key: "linksys", Name: "Linksys", Match: []string{"linksys"}, VPN: "unknown"},
	{Key: "tenda", Name: "Tenda", Match: []string{"tenda"}, VPN: "unknown"},
	{Key: "mercusys", Name: "Mercusys", Match: []string{"mercusys"}, VPN: "no"},
	{Key: "xiaomi", Name: "Xiaomi", Match: []string{"xiaomi", "miwifi"}, VPN: "no"},
	{Key: "ubiquiti", Name: "Ubiquiti", Match: []string{"ubiquiti", "unifi"}, VPN: "wireguard",
		Steps: []string{
			"In the UniFi app or console, go to VPN, VPN Server, and create a WireGuard server.",
			"Add a client for your phone and download its file.",
			stepsTail,
		}},
	{Key: "draytek", Name: "DrayTek", Match: []string{"draytek", "vigor"}, VPN: "some"},
	// Routers that internet providers hand out rarely have a VPN server.
	{Key: "huawei", Name: "Huawei", Match: []string{"huawei"}, VPN: "no"},
	{Key: "zte", Name: "ZTE", Match: []string{"zte"}, VPN: "no"},
	{Key: "nokia", Name: "Nokia", Match: []string{"nokia"}, VPN: "no"},
	{Key: "sagemcom", Name: "Sagemcom", Match: []string{"sagemcom"}, VPN: "no"},
	{Key: "technicolor", Name: "Technicolor", Match: []string{"technicolor"}, VPN: "no"},
}

var (
	routerMu   sync.Mutex
	routerLast *RouterInfo
	routerAt   time.Time
)

func detectRouter(fresh bool) RouterInfo {
	routerMu.Lock()
	defer routerMu.Unlock()
	if !fresh && routerLast != nil && time.Since(routerAt) < 5*time.Minute {
		r := *routerLast
		r.Endpoint = endpointProblems(r.WanIP)
		return r
	}
	r := RouterInfo{Nat: "unknown", VPN: "unknown", Checked: time.Now().Format("15:04")}
	r.Gateway = defaultGateway()
	if r.Gateway == "" {
		r.Steps = []string{"This PC is not connected to a router right now. Connect it to your home network and check again."}
		return r
	}
	host := r.Gateway
	if !strings.Contains(host, ":") || strings.Count(host, ":") > 1 {
		host = net.JoinHostPort(r.Gateway, "80")
	}
	r.OpenURL = "http://" + strings.TrimSuffix(host, ":80") + "/"

	var seen []string // everything the router says about itself, in lower case
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	var wg sync.WaitGroup
	var up upnpInfo
	wg.Add(1)
	go func() { defer wg.Done(); up = upnpLookup(ctx, r.Gateway) }()
	page := routerPage(ctx, host)
	wg.Wait()

	seen = append(seen, strings.ToLower(page.title), strings.ToLower(page.server), strings.ToLower(page.body),
		strings.ToLower(up.Manufacturer), strings.ToLower(up.ModelName), strings.ToLower(up.FriendlyName))
	all := strings.Join(seen, " ")
	var b *routerBrand
	for i := range routerBrands {
		for _, m := range routerBrands[i].Match {
			if strings.Contains(all, m) {
				b = &routerBrands[i]
				break
			}
		}
		if b != nil {
			break
		}
	}
	if b != nil {
		r.Brand, r.VPN, r.Note = b.Name, b.VPN, b.Note
		if b.Path != "" {
			r.OpenURL = "http://" + strings.TrimSuffix(host, ":80") + b.Path
		}
	} else if up.Manufacturer != "" {
		r.Brand = strings.TrimSpace(up.Manufacturer)
	}
	r.Model = strings.TrimSpace(strings.Join(nonEmpty(up.ModelName, up.ModelNumber), " "))
	if m := regexp.MustCompile(`HW:\s*([A-Za-z0-9][\w.-]*(?:\s+V[\d.]+)?)`).FindStringSubmatch(page.body); m != nil {
		r.Model = m[1]
	} else if r.Model == "" && b != nil && b.Key == "cudy" && len(page.title) < 30 {
		r.Model = page.title
	}
	if m := regexp.MustCompile(`FW:\s*v?(\d+(?:\.\d+)+)`).FindStringSubmatch(page.body); m != nil {
		r.Firmware = m[1]
	} else if up.Firmware != "" {
		r.Firmware = up.Firmware
	}

	r.WanIP = up.WanIP
	r.Nat = natKind(r.WanIP)
	r.Steps = routerSteps(b, r)
	r.Endpoint = endpointProblems(r.WanIP)
	routerLast, routerAt = &r, time.Now()
	return r
}

func nonEmpty(s ...string) []string {
	var out []string
	for _, v := range s {
		if v = strings.TrimSpace(v); v != "" && !strings.Contains(strings.Join(out, " "), v) {
			out = append(out, v)
		}
	}
	return out
}

func natKind(wan string) string {
	ip := net.ParseIP(wan)
	if ip == nil || ip.IsUnspecified() {
		return "unknown"
	}
	_, cg, _ := net.ParseCIDR("100.64.0.0/10")
	switch {
	case cg.Contains(ip):
		return "cgnat"
	case ip.IsPrivate():
		return "double"
	}
	return "ok"
}

func routerSteps(b *routerBrand, r RouterInfo) []string {
	if b != nil && len(b.Steps) > 0 {
		return b.Steps
	}
	switch r.VPN {
	case "openvpn":
		return []string{"This router has an OpenVPN server but no WireGuard. PC Power only works with WireGuard for now."}
	case "no":
		return []string{"Routers like this one, often supplied by internet providers, usually have no VPN server."}
	}
	return []string{
		"Sign in to the router and look for VPN, VPN Server or WireGuard.",
		"If it has a WireGuard server, turn it on, allow access to the local network, and add a client for your phone.",
		stepsTail,
	}
}

// endpointProblems compares the router address in the saved VPN profiles with the router's
// current internet address. Most home connections get a new address now and then, and a profile
// that points at the old one stops working away from home.
func endpointProblems(wan string) []string {
	wanIP := net.ParseIP(wan)
	var out []string
	mu.Lock()
	defer mu.Unlock()
	for _, p := range cfg.Vpn {
		host, _, err := net.SplitHostPort(p.Endpoint)
		if err != nil {
			host = p.Endpoint
		}
		ip := net.ParseIP(host)
		if ip == nil {
			continue // a name (DDNS) follows the router by itself
		}
		if wanIP != nil && natKind(wan) == "ok" && !ip.Equal(wanIP) {
			out = append(out, fmt.Sprintf("%s points at %s, but your router's internet address is now %s. Away from home it will not connect. Turn on DDNS on the router, then download the phone's file again.", p.Name, host, wan))
		} else {
			out = append(out, fmt.Sprintf("%s uses your internet address %s. If your provider changes it, the VPN stops working away from home. Turning on DDNS on the router, if it has it, avoids that.", p.Name, host))
		}
	}
	return out
}

// ---- the router's web page ----

type pageInfo struct{ title, server, body string }

func routerPage(ctx context.Context, host string) pageInfo {
	client := &http.Client{
		Timeout: 4 * time.Second,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) > 4 || req.URL.Host != host && req.URL.Hostname() != strings.Split(host, ":")[0] {
				return http.ErrUseLastResponse // stay on the router
			}
			return nil
		},
	}
	var best pageInfo
	for _, path := range []string{"/", "/cgi-bin/luci/"} {
		req, _ := http.NewRequestWithContext(ctx, "GET", "http://"+host+path, nil)
		resp, err := client.Do(req)
		if err != nil {
			continue
		}
		data, _ := io.ReadAll(io.LimitReader(resp.Body, 256<<10))
		resp.Body.Close()
		p := pageInfo{server: resp.Header.Get("Server"), body: textOf(data)}
		if m := regexp.MustCompile(`(?is)<title[^>]*>(.*?)</title>`).FindSubmatch(data); m != nil {
			p.title = strings.TrimSpace(html.UnescapeString(string(m[1])))
		}
		best.title, best.server = firstOf(best.title, p.title), firstOf(best.server, p.server)
		best.body += " " + p.body
		if strings.Contains(strings.ToLower(p.body), "hw:") {
			break
		}
	}
	return best
}

func firstOf(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// textOf keeps the visible text and the attributes that often name the router, without scripts.
func textOf(b []byte) string {
	s := regexp.MustCompile(`(?is)<script.*?</script>|<style.*?</style>`).ReplaceAll(b, []byte(" "))
	s = regexp.MustCompile(`(?s)<[^>]*>`).ReplaceAll(s, []byte(" "))
	t := html.UnescapeString(string(s))
	return strings.Join(strings.Fields(t), " ")
}

// ---- UPnP: most routers say what they are, and their internet address, without a password ----

type upnpInfo struct {
	Manufacturer, ModelName, ModelNumber, FriendlyName, Firmware, WanIP string
}

func upnpLookup(ctx context.Context, gateway string) upnpInfo {
	var info upnpInfo
	if os.Getenv("PCPOWER_NO_SSDP") == "1" {
		return info
	}
	gwIP := net.ParseIP(strings.Split(gateway, ":")[0])
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{})
	if err != nil {
		return info
	}
	defer conn.Close()
	msg := "M-SEARCH * HTTP/1.1\r\nHOST: 239.255.255.250:1900\r\nMAN: \"ssdp:discover\"\r\nMX: 2\r\nST: urn:schemas-upnp-org:device:InternetGatewayDevice:1\r\n\r\n"
	dst := &net.UDPAddr{IP: net.IPv4(239, 255, 255, 250), Port: 1900}
	for i := 0; i < 2; i++ {
		conn.WriteToUDP([]byte(msg), dst)
	}
	deadline := time.Now().Add(2500 * time.Millisecond)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	conn.SetReadDeadline(deadline)
	buf := make([]byte, 2048)
	var location string
	for location == "" {
		n, from, err := conn.ReadFromUDP(buf)
		if err != nil {
			return info
		}
		if gwIP != nil && !from.IP.Equal(gwIP) {
			continue // only the router this PC uses
		}
		resp, err := http.ReadResponse(bufio.NewReader(bytes.NewReader(buf[:n])), nil)
		if err != nil {
			continue
		}
		location = resp.Header.Get("Location")
	}
	u, err := url.Parse(location)
	if err != nil || (gwIP != nil && !net.ParseIP(u.Hostname()).Equal(gwIP)) {
		return info
	}
	client := &http.Client{Timeout: 3 * time.Second}
	req, _ := http.NewRequestWithContext(ctx, "GET", location, nil)
	resp, err := client.Do(req)
	if err != nil {
		return info
	}
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 128<<10))
	resp.Body.Close()
	var desc struct {
		Device upnpDevice `xml:"device"`
	}
	if xml.Unmarshal(data, &desc) != nil {
		return info
	}
	d := desc.Device
	info.Manufacturer, info.ModelName, info.ModelNumber, info.FriendlyName = d.Manufacturer, d.ModelName, d.ModelNumber, d.FriendlyName
	if svc, ok := d.find(); ok {
		ctrl, err := u.Parse(svc.ControlURL)
		if err == nil {
			info.WanIP = upnpExternalIP(ctx, ctrl.String(), svc.ServiceType)
		}
	}
	return info
}

type upnpService struct {
	ServiceType string `xml:"serviceType"`
	ControlURL  string `xml:"controlURL"`
}

type upnpDevice struct {
	Manufacturer string        `xml:"manufacturer"`
	ModelName    string        `xml:"modelName"`
	ModelNumber  string        `xml:"modelNumber"`
	FriendlyName string        `xml:"friendlyName"`
	Services     []upnpService `xml:"serviceList>service"`
	Devices      []upnpDevice  `xml:"deviceList>device"`
}

func (d upnpDevice) find() (upnpService, bool) {
	for _, s := range d.Services {
		if strings.Contains(s.ServiceType, "WANIPConnection") || strings.Contains(s.ServiceType, "WANPPPConnection") {
			return s, true
		}
	}
	for _, c := range d.Devices {
		if s, ok := c.find(); ok {
			return s, true
		}
	}
	return upnpService{}, false
}

func upnpExternalIP(ctx context.Context, control, service string) string {
	body := `<?xml version="1.0"?><s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/" s:encodingStyle="http://schemas.xmlsoap.org/soap/encoding/"><s:Body><u:GetExternalIPAddress xmlns:u="` + service + `"/></s:Body></s:Envelope>`
	req, _ := http.NewRequestWithContext(ctx, "POST", control, strings.NewReader(body))
	req.Header.Set("Content-Type", `text/xml; charset="utf-8"`)
	req.Header.Set("SOAPAction", `"`+service+`#GetExternalIPAddress"`)
	resp, err := (&http.Client{Timeout: 3 * time.Second}).Do(req)
	if err != nil {
		return ""
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 16<<10))
	if m := regexp.MustCompile(`<NewExternalIPAddress>\s*([0-9.]+)\s*</NewExternalIPAddress>`).FindSubmatch(data); m != nil {
		return string(m[1])
	}
	return ""
}

func hLocalRouter(w http.ResponseWriter, r *http.Request) {
	reply(w, 200, detectRouter(r.URL.Query().Get("fresh") == "1"))
}
