package main

// Small helpers that make setting up easier: the pairing QR code and the motherboard maker.

import (
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync"

	"rsc.io/qr"
)

// pairLink is what the QR code holds. The phone's camera opens it; with PC Power installed the
// app opens with this PC's address and code filled in, and without it the page says where to get
// the app. Everything after # stays on the phone: browsers never send it to the website.
func pairLink() string {
	ip, _, _ := netInfo()
	mu.Lock()
	defer mu.Unlock()
	v := url.Values{}
	v.Set("h", ip)
	v.Set("p", fmt.Sprint(cfg.Port))
	v.Set("c", cfg.Token)
	v.Set("n", cfg.Name)
	return "https://muneermiller.github.io/pc-power/pair/#" + v.Encode()
}

func hPairQR(w http.ResponseWriter, r *http.Request) {
	code, err := qr.Encode(pairLink(), qr.M)
	if err != nil {
		fail(w, 500, "Could not make the QR code.")
		return
	}
	code.Scale = 8
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("Cache-Control", "no-store")
	w.Write(code.PNG())
}

var (
	boardOnce          sync.Once
	boardMaker, boardM string
)

func hBoard(w http.ResponseWriter, r *http.Request) {
	boardOnce.Do(func() { boardMaker, boardM = boardInfo() })
	key := ""
	l := strings.ToLower(boardMaker)
	for _, k := range []string{"msi", "micro-star", "asus", "gigabyte", "asrock", "dell", "hp", "hewlett", "lenovo", "acer", "intel"} {
		if strings.Contains(l, k) {
			key = map[string]string{"micro-star": "msi", "hewlett": "hp"}[k]
			if key == "" {
				key = k
			}
			break
		}
	}
	reply(w, 200, map[string]string{"maker": boardMaker, "model": boardM, "key": key})
}
