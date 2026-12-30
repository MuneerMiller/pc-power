//go:build !windows

package main

import (
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"time"
)

const autostartSupported = false

func autostartGet() bool      { return false }
func autostartSet(bool) error { return fmt.Errorf("only available on Windows") }
func openWindow(url string)   { fmt.Println("Open", url) }
func canHibernate() bool      { return os.Getenv("PCPOWER_NO_HIBERNATE") != "1" }
func runTray()                { select {} }

func doPower(action string) error {
	cmds := map[string][]string{
		"shutdown": {"shutdown", "-h", "+1"}, "restart": {"shutdown", "-r", "+1"},
		"sleep": {"systemctl", "suspend"}, "hibernate": {"systemctl", "hibernate"}, "bios": {"systemctl", "reboot", "--firmware-setup"}, "cancel": {"shutdown", "-c"},
	}
	c := cmds[action]
	return exec.Command(c[0], c[1:]...).Run()
}

func wolRead() WolReport {
	if os.Getenv("PCPOWER_FAKE_WIFI") == "1" { // lets the Wi-Fi screens be tested away from Windows
		return WolReport{Supported: true, Connection: "wifi", Adapters: []WolAdapter{{Name: "Intel Wi-Fi 6 AX200", Magic: "Enabled", Pattern: "Disabled", Wifi: true, Active: true}}}
	}
	return WolReport{Supported: false}
}
func wolFix() error { return fmt.Errorf("only available on Windows") }

const wakeSupported = true

var (
	otherWakeTimer *time.Timer
	otherWakeFired = make(chan struct{}, 1)
)

func wakeInit() <-chan struct{} { return otherWakeFired }

func wakeArm(t time.Time) error {
	if otherWakeTimer != nil {
		otherWakeTimer.Stop()
	}
	if !t.IsZero() {
		otherWakeTimer = time.AfterFunc(time.Until(t), func() {
			select {
			case otherWakeFired <- struct{}{}:
			default:
			}
		})
	}
	return nil
}

func wakeKeepOn(time.Duration) {}

// ---- everything below stands in for Windows-only features, so the core can be run and tested anywhere ----

const installSupported = false

func installStart() error { return fmt.Errorf("only available on Windows") }

func platformMain() {
	background := flag.Bool("background", false, "start without opening the window")
	flag.Parse()
	dataDir = userDataDir()
	portableMain(*background)
}

// Tests set these to imitate a PC that is being used.
func envInt(name string, def int) int {
	if v, err := strconv.Atoi(os.Getenv(name)); err == nil {
		return v
	}
	return def
}

func sessionIdleSeconds() int {
	if _, err := os.Stat("/tmp/pcpower-not-busy"); err == nil { // lets a test end the "in use" state
		return 3600
	}
	return envInt("PCPOWER_FAKE_IDLE", 3600)
}
func sessionFullscreen() bool { return os.Getenv("PCPOWER_FAKE_FULLSCREEN") == "1" }
func sessionRun(cmd string)   { log.Printf("session action: %s", cmd) }

func powerRequests() []string {
	if b := os.Getenv("PCPOWER_FAKE_BLOCKER"); b != "" {
		if _, err := os.Stat("/tmp/pcpower-not-busy"); err != nil { // lets a test end the "busy" state
			return []string{b}
		}
	}
	return nil
}

func netBytes() (uint64, bool) { return 0, false }

// ---- network type and firewall: test hooks ----

func networkCategory(int) (string, string) {
	if c := os.Getenv("PCPOWER_FAKE_NETWORK"); c != "" {
		return c, "Test network"
	}
	return "private", "Test network"
}

func firewallState() string { return "unknown" }
func fixFirewall() error    { return nil }

func makeNetworkPrivate(int) error {
	os.Setenv("PCPOWER_FAKE_NETWORK", "private")
	return nil
}

func osVersion() string { return runtime.GOOS + " (test build)" }

// Test builds only: no DPAPI here, so the profile is merely tagged (the Windows build encrypts it).
func seal(plain []byte) ([]byte, error) { return append([]byte("test:"), plain...), nil }
func unseal(s []byte) ([]byte, error) {
	if len(s) < 5 || string(s[:5]) != "test:" {
		return nil, errors.New("not sealed")
	}
	return s[5:], nil
}

// testLan lets tests treat another network (e.g. loopback) as "this PC's own network".
func testLan() *net.IPNet {
	_, n, err := net.ParseCIDR(os.Getenv("PCPOWER_FAKE_LAN"))
	if err != nil {
		return nil
	}
	return n
}

// Test hooks for the Downloads watcher.
func downloadsDir() string { return os.Getenv("PCPOWER_DOWNLOADS") }

func confirmBox(text string) bool { return os.Getenv("PCPOWER_FAKE_CONFIRM") == "yes" }

func infoBox(text string) { log.Printf("info box: %s", text) }

func uptime() time.Duration {
	b, err := os.ReadFile("/proc/uptime")
	if err != nil {
		return 0
	}
	var s float64
	fmt.Sscan(string(b), &s)
	return time.Duration(s * float64(time.Second))
}

// defaultGateway: PCPOWER_FAKE_GATEWAY (host or host:port) for tests, else the Linux routing table.
func defaultGateway() string {
	if g := os.Getenv("PCPOWER_FAKE_GATEWAY"); g != "" {
		return g
	}
	b, err := os.ReadFile("/proc/net/route")
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(b), "\n")[1:] {
		f := strings.Fields(line)
		if len(f) > 2 && f[1] == "00000000" {
			var v uint32
			fmt.Sscanf(f[2], "%X", &v)
			return net.IPv4(byte(v), byte(v>>8), byte(v>>16), byte(v>>24)).String()
		}
	}
	return ""
}

func boardInfo() (maker, product string) {
	m, p, _ := strings.Cut(os.Getenv("PCPOWER_FAKE_BOARD"), "|")
	return m, p
}
