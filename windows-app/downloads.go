package main

// Watches the user's Downloads folder for a WireGuard profile (the .conf file the router makes for a
// VPN client). When one arrives, PC Power asks whether to add it as the phone's home VPN, adds it
// through the core's local API, and deletes the file, so the key is not left lying around.
// It runs in the signed-in user's session (the tray helper), never as the service.

import (
	"os"
	"path/filepath"
	"strings"
	"time"
)

func watchDownloads() {
	dir := downloadsDir()
	if dir == "" {
		return
	}
	since := time.Now().Add(-10 * time.Minute) // a file downloaded just before PC Power started still counts
	type seenFile struct {
		size int64
		done bool
	}
	seen := map[string]*seenFile{}
	for {
		time.Sleep(4 * time.Second)
		files, _ := filepath.Glob(filepath.Join(dir, "*.conf"))
		for _, f := range files {
			st, err := os.Stat(f)
			if err != nil || st.IsDir() || st.Size() > 8000 || st.ModTime().Before(since) {
				continue
			}
			s := seen[f]
			if s == nil {
				seen[f] = &seenFile{size: st.Size()} // wait one more round: the download may still be writing
				continue
			}
			if s.done {
				continue
			}
			if s.size != st.Size() {
				s.size = st.Size()
				continue
			}
			s.done = true
			data, err := os.ReadFile(f)
			if err != nil {
				continue
			}
			if _, err := parseWG(string(data)); err != nil {
				continue // some other .conf file: not ours to touch
			}
			name := strings.TrimSuffix(filepath.Base(f), filepath.Ext(f))
			if !confirmBox("PC Power found a WireGuard VPN profile in your Downloads:\n\n" + filepath.Base(f) +
				"\n\nAdd it as the home VPN for your phone?\n\nPC Power keeps it encrypted and deletes the downloaded file, so the key is not left lying around. Your phone picks it up the next time PC Power opens on it at home.") {
				continue
			}
			_, err = localCall("POST", "/api/local/vpn", map[string]string{"name": name, "conf": string(data)})
			switch {
			case err == nil:
				os.Remove(f)
				infoBox("Added. The downloaded file was deleted.\n\nNow open PC Power on your phone while it is on your home Wi-Fi.")
			case strings.Contains(err.Error(), "already added"):
				os.Remove(f)
				infoBox("That VPN profile was already added, so the downloaded copy was deleted.")
			default:
				infoBox("The VPN profile was not added: " + err.Error())
			}
		}
	}
}
