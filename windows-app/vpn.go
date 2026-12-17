package main

import (
	"bufio"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"strings"
	"time"
)

// ---- Home VPN: WireGuard profiles from the router, handed to paired phones ----
//
// The user adds a WireGuard profile (the .conf file their router makes for one client) in this PC's
// window. A paired phone that asks for it while it is at home, on this PC's own network, gets it over
// the pinned, encrypted connection and keeps it in the phone's secure storage. From then on the phone
// connects to the home network by itself whenever it is away.
//
// Security:
//   - The profile is kept encrypted with Windows DPAPI (only the account PC Power runs as can read it).
//   - It is only ever given to a paired phone, and only while that phone is on this PC's own network:
//     never over the internet and never over the VPN itself.
//   - Each profile goes to one phone only: the first paired phone to fetch it. WireGuard keys must not
//     be shared between devices, and a lost phone can be cut off by deleting its peer on the router.
//   - The phone does not use the router's "all traffic" route: it only sends the home network through
//     the tunnel (split tunnel), so the rest of its internet use is not affected.

type VpnProfile struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Sealed   string `json:"sealed"`          // the .conf, encrypted with DPAPI, base64
	Endpoint string `json:"endpoint"`        // router address:port, for showing only
	Address  string `json:"address"`         // the phone's address inside the tunnel
	Phone    string `json:"phone,omitempty"` // device ID of the phone it was given to
	Given    string `json:"given,omitempty"` // when it was given
	Added    string `json:"added"`
}

type wgConf struct {
	priv, addr, pub, psk, endpoint, dns string
	allowed                             []string
}

func parseWG(text string) (wgConf, error) {
	var c wgConf
	sec := ""
	sc := bufio.NewScanner(strings.NewReader(text))
	for sc.Scan() {
		l := strings.TrimSpace(sc.Text())
		if l == "" || strings.HasPrefix(l, "#") {
			continue
		}
		if strings.HasPrefix(l, "[") {
			sec = strings.ToLower(strings.Trim(l, "[]"))
			continue
		}
		k, v, ok := strings.Cut(l, "=")
		if !ok {
			return c, errors.New("this does not look like a WireGuard profile")
		}
		k, v = strings.ToLower(strings.TrimSpace(k)), strings.TrimSpace(v)
		switch sec + "." + k {
		case "interface.privatekey":
			c.priv = v
		case "interface.address":
			c.addr = v
		case "interface.dns":
			c.dns = v
		case "peer.publickey":
			c.pub = v
		case "peer.presharedkey":
			c.psk = v
		case "peer.endpoint":
			c.endpoint = v
		case "peer.allowedips":
			for _, a := range strings.Split(v, ",") {
				c.allowed = append(c.allowed, strings.TrimSpace(a))
			}
		}
	}
	key := func(s string) bool { b, err := base64.StdEncoding.DecodeString(s); return err == nil && len(b) == 32 }
	switch {
	case !key(c.priv):
		return c, errors.New("the profile has no valid private key")
	case !key(c.pub):
		return c, errors.New("the profile has no valid router public key")
	case c.psk != "" && !key(c.psk):
		return c, errors.New("the profile's preshared key is not valid")
	case c.endpoint == "":
		return c, errors.New("the profile does not say where the router is (Endpoint)")
	}
	if _, _, err := net.SplitHostPort(c.endpoint); err != nil {
		return c, errors.New("the router address in the profile is not valid")
	}
	if _, _, err := net.ParseCIDR(strings.Split(c.addr, ",")[0]); err != nil {
		return c, errors.New("the profile has no valid tunnel address")
	}
	return c, nil
}

// lanSubnet is this PC's own network, e.g. 192.168.10.0/24.
func lanSubnet() *net.IPNet {
	if n := testLan(); n != nil {
		return n
	}
	ip, _, _ := netInfo()
	ifaces, _ := net.Interfaces()
	for _, ifc := range ifaces {
		addrs, _ := ifc.Addrs()
		for _, a := range addrs {
			if n, ok := a.(*net.IPNet); ok && n.IP.String() == ip {
				return &net.IPNet{IP: n.IP.Mask(n.Mask), Mask: n.Mask}
			}
		}
	}
	return nil
}

// phoneConf is what the phone gets: the router's profile, with the routes narrowed to the home
// network and the tunnel's own small network, and without the router's DNS (the phone keeps its own).
func phoneConf(c wgConf, lan *net.IPNet) string {
	tunnel := strings.Split(c.addr, ",")[0]
	_, tnet, _ := net.ParseCIDR(tunnel)
	if ones, _ := tnet.Mask.Size(); ones > 24 {
		tnet = &net.IPNet{IP: tnet.IP.Mask(net.CIDRMask(24, 32)), Mask: net.CIDRMask(24, 32)}
	}
	routes := []string{tnet.String()}
	if lan != nil {
		routes = append(routes, lan.String())
	}
	var b strings.Builder
	b.WriteString("[Interface]\nPrivateKey = " + c.priv + "\nAddress = " + tunnel + "\n\n[Peer]\nPublicKey = " + c.pub + "\n")
	if c.psk != "" {
		b.WriteString("PresharedKey = " + c.psk + "\n")
	}
	b.WriteString("Endpoint = " + c.endpoint + "\nAllowedIPs = " + strings.Join(routes, ", ") + "\nPersistentKeepalive = 25\n")
	return b.String()
}

func vpnList() []map[string]string {
	out := []map[string]string{}
	names := map[string]string{}
	for _, d := range cfg.Devices {
		names[d.ID] = d.Name
	}
	for _, p := range cfg.Vpn {
		phone := ""
		if p.Phone != "" {
			phone = names[p.Phone]
			if phone == "" {
				phone = "a phone that is no longer paired"
			}
		}
		out = append(out, map[string]string{"id": p.ID, "name": p.Name, "endpoint": p.Endpoint, "address": p.Address, "phone": phone, "given": p.Given, "added": p.Added})
	}
	return out
}

func hLocalVpnList(w http.ResponseWriter, r *http.Request) {
	mu.Lock()
	defer mu.Unlock()
	reply(w, 200, map[string]any{"profiles": vpnList(), "lan": func() string {
		if n := lanSubnet(); n != nil {
			return n.String()
		}
		return ""
	}()})
}

func hLocalVpnAdd(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<14)
	var b struct{ Name, Conf string }
	if err := decodeJSON(r, &b); err != nil {
		fail(w, 400, "Could not read the profile.")
		return
	}
	c, err := parseWG(b.Conf)
	if err != nil {
		fail(w, 400, "Not added: "+err.Error()+".")
		return
	}
	sealed, err := seal([]byte(b.Conf))
	if err != nil {
		fail(w, 500, "Windows could not encrypt the profile: "+err.Error())
		return
	}
	name := strings.TrimSpace(b.Name)
	if name == "" || len(name) > 60 {
		name = "Home VPN"
	}
	mu.Lock()
	for _, p := range cfg.Vpn {
		if p.Address == c.addr && p.Endpoint == c.endpoint {
			mu.Unlock()
			fail(w, 409, "This profile is already added.")
			return
		}
	}
	cfg.Vpn = append(cfg.Vpn, VpnProfile{ID: newID(), Name: name, Sealed: base64.StdEncoding.EncodeToString(sealed),
		Endpoint: c.endpoint, Address: c.addr, Added: time.Now().Format(time.RFC3339)})
	addEventLocked("vpn", "Home VPN profile \""+name+"\" added")
	saveConfig()
	mu.Unlock()
	reply(w, 200, map[string]any{"ok": true, "message": "Added. Open PC Power on your phone while it is on your home Wi-Fi and it picks the profile up by itself."})
}

func hLocalVpnDelete(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	mu.Lock()
	defer mu.Unlock()
	for i, p := range cfg.Vpn {
		if p.ID == id {
			cfg.Vpn = append(cfg.Vpn[:i], cfg.Vpn[i+1:]...)
			addEventLocked("vpn", "Home VPN profile \""+p.Name+"\" removed from this PC")
			saveConfig()
			reply(w, 200, map[string]any{"ok": true, "message": "Removed from this PC. To cut a phone off completely, also delete its client on the router."})
			return
		}
	}
	fail(w, 404, "Profile not found.")
}

// hPhoneVpn gives the calling phone its profile: the one already given to it, else the first one not
// given to anyone. Only on this PC's own network: never over the internet or over the VPN itself.
func hPhoneVpn(w http.ResponseWriter, r *http.Request) {
	lan := lanSubnet()
	if ip := remoteIP(r); lan == nil || ip == nil || !lan.Contains(ip) {
		fail(w, 403, "The VPN profile is only handed over at home, on this PC's own network.")
		return
	}
	id := phoneID(r)
	mu.Lock()
	idx := -1
	for i, p := range cfg.Vpn {
		if p.Phone == id {
			idx = i
			break
		}
	}
	if idx < 0 {
		for i, p := range cfg.Vpn {
			if p.Phone == "" {
				idx = i
				break
			}
		}
	}
	if idx < 0 {
		mu.Unlock()
		reply(w, 200, map[string]any{"profile": nil})
		return
	}
	p := cfg.Vpn[idx]
	mu.Unlock()
	raw, _ := base64.StdEncoding.DecodeString(p.Sealed)
	plain, err := unseal(raw)
	if err != nil {
		fail(w, 500, "This PC can no longer read the VPN profile. Remove it in the PC Power window and add it again.")
		return
	}
	c, err := parseWG(string(plain))
	if err != nil {
		fail(w, 500, "The stored VPN profile is not valid. Remove it and add it again.")
		return
	}
	mu.Lock()
	if cfg.Vpn[idx].ID == p.ID && cfg.Vpn[idx].Phone == "" {
		cfg.Vpn[idx].Phone, cfg.Vpn[idx].Given = id, time.Now().Format(time.RFC3339)
		addEventLocked("vpn", "Home VPN profile \""+p.Name+"\" given to "+who(r))
		saveConfig()
	}
	mu.Unlock()
	reply(w, 200, map[string]any{"profile": map[string]string{"id": p.ID, "name": p.Name, "conf": phoneConf(c, lan), "lanHost": func() string { ip, _, _ := netInfo(); return ip }()}})
}

// A profile given to a phone stays with that phone, even if the phone is unpaired: that phone still
// holds the key, so handing it to another phone would leave the old one able to connect. To replace a
// phone, delete its client on the router and add a new profile here.

func decodeJSON(r *http.Request, v any) error { return json.NewDecoder(r.Body).Decode(v) }
