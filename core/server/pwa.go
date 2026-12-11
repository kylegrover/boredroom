package server

import (
	"bytes"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"math"
	"net/http"
	"strings"
	"sync"

	"github.com/kylegrover/boredroom/core/app"
)

func (s *Server) handleManifest(w http.ResponseWriter, r *http.Request) {
	m := map[string]any{
		"name":             title(),
		"short_name":       title(),
		"start_url":        "/",
		"scope":            "/",
		"display":          "standalone",
		"background_color": "#14171d",
		"theme_color":      "#1d2330",
		"description":      "A few minutes of learning instead of scrolling.",
		"icons": []map[string]string{
			{"src": "/icon-192.png", "sizes": "192x192", "type": "image/png"},
			{"src": "/icon-512.png", "sizes": "512x512", "type": "image/png"},
			{"src": "/icon-maskable-512.png", "sizes": "512x512", "type": "image/png", "purpose": "maskable"},
		},
	}
	w.Header().Set("Content-Type", "application/manifest+json")
	json.NewEncoder(w).Encode(m)
}

var (
	iconMu    sync.Mutex
	iconCache = map[[2]int][]byte{}
)

// iconHandler draws the app icon: five dots in a ring around one, the
// shape of a short round of cards. Full bleed when maskable.
func iconHandler(size int, fullBleed bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		key := [2]int{size, 0}
		if fullBleed {
			key[1] = 1
		}
		iconMu.Lock()
		b, ok := iconCache[key]
		if !ok {
			b = drawIcon(size, fullBleed)
			iconCache[key] = b
		}
		iconMu.Unlock()
		w.Header().Set("Content-Type", "image/png")
		w.Header().Set("Cache-Control", "public, max-age=604800")
		w.Write(b)
	}
}

func drawIcon(size int, fullBleed bool) []byte {
	img := image.NewRGBA(image.Rect(0, 0, size, size))
	bg := color.RGBA{0x1d, 0x23, 0x30, 0xff}
	dot := color.RGBA{0x6b, 0x9c, 0xff, 0xff}
	dim := color.RGBA{0x4a, 0x56, 0x70, 0xff}
	s := float64(size)
	radius := s * 0.22
	if fullBleed {
		radius = 0
	}
	inRounded := func(x, y float64) bool {
		if radius == 0 {
			return true
		}
		cx := math.Max(radius, math.Min(s-radius, x))
		cy := math.Max(radius, math.Min(s-radius, y))
		return math.Hypot(x-cx, y-cy) <= radius
	}
	type circle struct {
		x, y, r float64
		c       color.RGBA
	}
	var cs []circle
	ring := s * 0.25
	if fullBleed {
		ring = s * 0.2
	}
	for i := 0; i < 5; i++ {
		a := -math.Pi/2 + float64(i)*2*math.Pi/5
		c := dim
		if i < 3 {
			c = dot
		}
		cs = append(cs, circle{s/2 + ring*math.Cos(a), s/2 + ring*math.Sin(a), s * 0.07, c})
	}
	cs = append(cs, circle{s / 2, s / 2, s * 0.09, color.RGBA{0xe9, 0xe9, 0xec, 0xff}})
	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			fx, fy := float64(x)+0.5, float64(y)+0.5
			if !inRounded(fx, fy) {
				continue
			}
			px := bg
			for _, c := range cs {
				if math.Hypot(fx-c.x, fy-c.y) <= c.r {
					px = c.c
				}
			}
			img.SetRGBA(x, y, px)
		}
	}
	var buf bytes.Buffer
	png.Encode(&buf, img)
	return buf.Bytes()
}

// title is the app's name, with the instance label when one is set, so a
// dev copy installed on a phone is easy to tell apart.
func title() string {
	if l := app.EnvLabel(); l != "" {
		return app.Name + " " + strings.ToUpper(l)
	}
	return app.Name
}
