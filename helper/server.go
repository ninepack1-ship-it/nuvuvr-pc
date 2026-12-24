// NuvuVR PC 도우미: shares chosen video folders with the NuvuVR headset app on the same Wi-Fi.
// No Windows account or password: the headset pairs once with a 4-digit code shown on the PC.
package main

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log"
	"math/big"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"bytes"
	"image"
	"image/jpeg"
)

const (
	httpPort      = 47820
	discoveryPort = 47821
	protoVersion  = 1
)

var videoExt = map[string]bool{".mp4": true, ".mkv": true, ".webm": true, ".mov": true, ".m4v": true, ".ts": true, ".m2ts": true,
	".mts": true, ".avi": true, ".3gp": true, ".flv": true, ".f4v": true, ".wmv": true, ".asf": true, ".mpg": true, ".mpeg": true,
	".vob": true, ".rm": true, ".rmvb": true, ".divx": true, ".ogv": true, ".3g2": true}
var subExt = []string{".srt", ".smi", ".sami", ".vtt", ".ko.srt", ".kor.srt", ".ko.smi"}

// Device is one paired headset.
type Device struct {
	Name  string `json:"name"`
	Token string `json:"token"`
	Added string `json:"added"`
}

// Config is saved as JSON in the user's settings folder.
type Config struct {
	ID        string   `json:"id"`
	Folders   []string `json:"folders"`
	Devices   []Device `json:"devices"`
	AutoStart bool     `json:"autostart"`
}

type App struct {
	mu        sync.Mutex
	cfg       Config
	cfgPath   string
	pairCode  string
	pairUntil time.Time
	pairTries int
	showCode  func(code string) // shows the code on the PC screen
	onChange  func()            // tray refresh
	lastSeen  string
}

func randHex(n int) string {
	b := make([]byte, n)
	rand.Read(b)
	return hex.EncodeToString(b)
}

func pcName() string {
	if n := os.Getenv("COMPUTERNAME"); n != "" {
		return n
	}
	n, _ := os.Hostname()
	if n == "" {
		n = "PC"
	}
	return n
}

func (a *App) load() {
	b, err := os.ReadFile(a.cfgPath)
	if err == nil {
		json.Unmarshal(b, &a.cfg)
	}
	if a.cfg.ID == "" {
		a.cfg.ID = randHex(8)
	}
	if len(a.cfg.Folders) == 0 {
		a.cfg.Folders = defaultFolders()
	}
	a.save()
}

func (a *App) save() {
	os.MkdirAll(filepath.Dir(a.cfgPath), 0o700)
	b, _ := json.MarshalIndent(a.cfg, "", "  ")
	os.WriteFile(a.cfgPath, b, 0o600)
}

func (a *App) changed() {
	if a.onChange != nil {
		a.onChange()
	}
}

func defaultFolders() []string {
	home, _ := os.UserHomeDir()
	var out []string
	for _, d := range []string{"Videos", "Movies"} {
		p := filepath.Join(home, d)
		if st, err := os.Stat(p); err == nil && st.IsDir() {
			out = append(out, p)
		}
	}
	if len(out) == 0 && home != "" {
		out = append(out, home)
	}
	return out
}

// folderNames gives each shared folder a unique top-level name ("Videos", "Videos (2)").
func (a *App) folderNames() []string {
	names := make([]string, len(a.cfg.Folders))
	used := map[string]int{}
	for i, f := range a.cfg.Folders {
		n := filepath.Base(f)
		if n == "" || n == "." || n == string(filepath.Separator) || strings.HasSuffix(n, ":\\") {
			n = f
		}
		used[strings.ToLower(n)]++
		if c := used[strings.ToLower(n)]; c > 1 {
			n = fmt.Sprintf("%s (%d)", n, c)
		}
		names[i] = n
	}
	return names
}

// resolve turns "Videos/2024/a.mp4" into a real path inside one of the shared folders, or "".
func (a *App) resolve(rel string) string {
	rel = strings.Trim(strings.ReplaceAll(rel, "\\", "/"), "/")
	if rel == "" {
		return ""
	}
	parts := strings.SplitN(rel, "/", 2)
	a.mu.Lock()
	names := a.folderNames()
	folders := append([]string(nil), a.cfg.Folders...)
	a.mu.Unlock()
	for i, n := range names {
		if n != parts[0] {
			continue
		}
		root := filepath.Clean(folders[i])
		if len(parts) == 1 {
			return root
		}
		for _, seg := range strings.Split(parts[1], "/") {
			if seg == ".." || seg == "." || strings.ContainsAny(seg, ":") {
				return ""
			}
		}
		p := filepath.Clean(filepath.Join(root, filepath.FromSlash(parts[1])))
		rootSep := root
		if !strings.HasSuffix(rootSep, string(filepath.Separator)) {
			rootSep += string(filepath.Separator)
		}
		if p != root && !strings.HasPrefix(p, rootSep) {
			return ""
		}
		return p
	}
	return ""
}

func (a *App) authorized(r *http.Request) bool {
	t := r.URL.Query().Get("t")
	if h := r.Header.Get("Authorization"); strings.HasPrefix(h, "Bearer ") {
		t = strings.TrimPrefix(h, "Bearer ")
	}
	if t == "" {
		return false
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	for i, d := range a.cfg.Devices {
		if subtle.ConstantTimeCompare([]byte(d.Token), []byte(t)) == 1 {
			a.lastSeen = d.Name
			_ = i
			return true
		}
	}
	return false
}

func writeJSON(w http.ResponseWriter, code int, v interface{}) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(v)
}

func (a *App) info() map[string]interface{} {
	return map[string]interface{}{"app": "nuvu-pc", "v": protoVersion, "id": a.cfg.ID, "name": pcName(), "port": httpPort}
}

func (a *App) routes() *http.ServeMux {
	m := http.NewServeMux()
	m.HandleFunc("/hello", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, a.info())
	})
	// Step 1: the headset asks to pair; the PC shows a 4-digit code.
	m.HandleFunc("/pair/start", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeJSON(w, 405, map[string]string{"error": "POST"})
			return
		}
		n, _ := rand.Int(rand.Reader, big.NewInt(10000))
		code := fmt.Sprintf("%04d", n.Int64())
		a.mu.Lock()
		a.pairCode = code
		a.pairUntil = time.Now().Add(5 * time.Minute)
		a.pairTries = 0
		a.mu.Unlock()
		log.Printf("pairing code %s", code)
		if a.showCode != nil {
			go a.showCode(code)
		}
		writeJSON(w, 200, map[string]interface{}{"ok": true})
	})
	// Step 2: the headset sends the code it was told; it gets a token kept for good.
	m.HandleFunc("/pair/finish", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeJSON(w, 405, map[string]string{"error": "POST"})
			return
		}
		r.ParseForm()
		code, dev := r.Form.Get("code"), r.Form.Get("device")
		if dev == "" {
			dev = "Quest"
		}
		a.mu.Lock()
		ok := a.pairCode != "" && time.Now().Before(a.pairUntil) && subtle.ConstantTimeCompare([]byte(code), []byte(a.pairCode)) == 1
		if !ok {
			a.pairTries++
			if a.pairTries >= 5 {
				a.pairCode = "" // too many wrong tries: ask again for a new code
			}
			a.mu.Unlock()
			writeJSON(w, 403, map[string]string{"error": "code"})
			return
		}
		tok := randHex(16)
		a.cfg.Devices = append(a.cfg.Devices, Device{Name: dev, Token: tok, Added: time.Now().Format("2006-01-02 15:04")})
		a.pairCode = ""
		a.save()
		a.mu.Unlock()
		a.changed()
		writeJSON(w, 200, map[string]interface{}{"token": tok, "id": a.cfg.ID, "name": pcName()})
	})
	// Folder listing: dirs, videos, and the subtitle that goes with each video.
	m.HandleFunc("/api/list", func(w http.ResponseWriter, r *http.Request) {
		if !a.authorized(r) {
			writeJSON(w, 401, map[string]string{"error": "pair"})
			return
		}
		rel := strings.Trim(r.URL.Query().Get("path"), "/")
		type file struct {
			Name string `json:"name"`
			Size int64  `json:"size"`
			Sub  string `json:"sub,omitempty"`
		}
		res := struct {
			Dirs  []string `json:"dirs"`
			Files []file   `json:"files"`
		}{Dirs: []string{}, Files: []file{}}
		if rel == "" {
			a.mu.Lock()
			res.Dirs = a.folderNames()
			a.mu.Unlock()
			writeJSON(w, 200, res)
			return
		}
		dir := a.resolve(rel)
		ents, err := os.ReadDir(dir)
		if dir == "" || err != nil {
			writeJSON(w, 404, map[string]string{"error": "folder"})
			return
		}
		names := map[string]bool{}
		for _, e := range ents {
			names[strings.ToLower(e.Name())] = true
		}
		for _, e := range ents {
			n := e.Name()
			if strings.HasPrefix(n, ".") || strings.HasPrefix(n, "$") {
				continue
			}
			if e.IsDir() {
				res.Dirs = append(res.Dirs, n)
				continue
			}
			ext := strings.ToLower(filepath.Ext(n))
			if !videoExt[ext] {
				continue
			}
			info, _ := e.Info()
			f := file{Name: n}
			if info != nil {
				f.Size = info.Size()
			}
			base := n[:len(n)-len(filepath.Ext(n))]
			for _, se := range subExt {
				if names[strings.ToLower(base+se)] {
					for _, e2 := range ents {
						if strings.EqualFold(e2.Name(), base+se) {
							f.Sub = rel + "/" + e2.Name()
						}
					}
					break
				}
			}
			res.Files = append(res.Files, f)
		}
		sort.Slice(res.Dirs, func(i, j int) bool { return strings.ToLower(res.Dirs[i]) < strings.ToLower(res.Dirs[j]) })
		sort.Slice(res.Files, func(i, j int) bool { return strings.ToLower(res.Files[i].Name) < strings.ToLower(res.Files[j].Name) })
		writeJSON(w, 200, res)
	})
	// Thumbnail: the picture Windows Explorer shows for the file, as a small JPEG (cached).
	m.HandleFunc("/thumb/", func(w http.ResponseWriter, r *http.Request) {
		if !a.authorized(r) {
			http.Error(w, "pair", 401)
			return
		}
		p := a.resolve(strings.TrimPrefix(r.URL.Path, "/thumb/"))
		st, err := os.Stat(p)
		if p == "" || err != nil || st.IsDir() {
			http.NotFound(w, r)
			return
		}
		b, err := a.thumb(p, st.ModTime())
		if err != nil {
			http.Error(w, "no thumbnail", 404)
			return
		}
		w.Header().Set("Content-Type", "image/jpeg")
		w.Header().Set("Cache-Control", "max-age=86400")
		w.Write(b)
	})
	// The file itself, with Range support so the player can seek.
	m.HandleFunc("/f/", func(w http.ResponseWriter, r *http.Request) {
		if !a.authorized(r) {
			http.Error(w, "pair", 401)
			return
		}
		p := a.resolve(strings.TrimPrefix(r.URL.Path, "/f/"))
		if p == "" {
			http.NotFound(w, r)
			return
		}
		st, err := os.Stat(p)
		if err != nil || st.IsDir() {
			http.NotFound(w, r)
			return
		}
		f, err := os.Open(p)
		if err != nil {
			http.Error(w, "open", 500)
			return
		}
		defer f.Close()
		http.ServeContent(w, r, st.Name(), st.ModTime(), f)
	})
	return m
}

// discovery answers "NUVU_DISCOVER" broadcasts with who we are.
func (a *App) discovery() {
	pc, err := net.ListenPacket("udp4", fmt.Sprintf(":%d", discoveryPort))
	if err != nil {
		log.Printf("discovery: %v", err)
		return
	}
	buf := make([]byte, 512)
	for {
		n, addr, err := pc.ReadFrom(buf)
		if err != nil {
			continue
		}
		if !strings.HasPrefix(string(buf[:n]), "NUVU_DISCOVER") {
			continue
		}
		b, _ := json.Marshal(a.info())
		pc.WriteTo(b, addr)
	}
}

func (a *App) serve() error {
	ln, err := net.Listen("tcp4", fmt.Sprintf(":%d", httpPort))
	if err != nil {
		return err
	}
	go a.discovery()
	srv := &http.Server{Handler: a.routes(), ReadHeaderTimeout: 15 * time.Second}
	go srv.Serve(ln)
	return nil
}

func (a *App) addFolder(p string) {
	if p == "" {
		return
	}
	a.mu.Lock()
	for _, f := range a.cfg.Folders {
		if strings.EqualFold(f, p) {
			a.mu.Unlock()
			return
		}
	}
	a.cfg.Folders = append(a.cfg.Folders, p)
	a.save()
	a.mu.Unlock()
	a.changed()
}

func (a *App) removeFolder(i int) {
	a.mu.Lock()
	if i >= 0 && i < len(a.cfg.Folders) {
		a.cfg.Folders = append(a.cfg.Folders[:i], a.cfg.Folders[i+1:]...)
		a.save()
	}
	a.mu.Unlock()
	a.changed()
}

func (a *App) forgetDevices() {
	a.mu.Lock()
	a.cfg.Devices = nil
	a.save()
	a.mu.Unlock()
	a.changed()
}

type thumbEntry struct {
	mod  time.Time
	data []byte
	err  error
}

var (
	thumbMu    sync.Mutex
	thumbCache = map[string]thumbEntry{}
	thumbSem   = make(chan struct{}, 2) // at most two made at once
)

// thumb returns a JPEG (at most 512 px wide) of the Explorer thumbnail, cached by path and time.
func (a *App) thumb(p string, mod time.Time) ([]byte, error) {
	thumbMu.Lock()
	if e, ok := thumbCache[p]; ok && e.mod.Equal(mod) {
		thumbMu.Unlock()
		return e.data, e.err
	}
	thumbMu.Unlock()
	thumbSem <- struct{}{}
	data, err := thumbJPEG(p)
	<-thumbSem
	thumbMu.Lock()
	if len(thumbCache) > 2000 {
		thumbCache = map[string]thumbEntry{}
	}
	thumbCache[p] = thumbEntry{mod: mod, data: data, err: err}
	thumbMu.Unlock()
	return data, err
}

// shrink scales an image down (box filter) so its width is at most max.
func shrink(src image.Image, max int) image.Image {
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	if w <= max {
		return src
	}
	nw, nh := max, h*max/w
	if nh < 1 {
		nh = 1
	}
	dst := image.NewRGBA(image.Rect(0, 0, nw, nh))
	for y := 0; y < nh; y++ {
		sy0, sy1 := y*h/nh, (y+1)*h/nh
		if sy1 <= sy0 {
			sy1 = sy0 + 1
		}
		for x := 0; x < nw; x++ {
			sx0, sx1 := x*w/nw, (x+1)*w/nw
			if sx1 <= sx0 {
				sx1 = sx0 + 1
			}
			var r, g, bb, n uint32
			for yy := sy0; yy < sy1; yy++ {
				for xx := sx0; xx < sx1; xx++ {
					cr, cg, cb, _ := src.At(b.Min.X+xx, b.Min.Y+yy).RGBA()
					r += cr >> 8
					g += cg >> 8
					bb += cb >> 8
					n++
				}
			}
			i := (y*nw + x) * 4
			dst.Pix[i], dst.Pix[i+1], dst.Pix[i+2], dst.Pix[i+3] = uint8(r/n), uint8(g/n), uint8(bb/n), 255
		}
	}
	return dst
}

// makeThumbJPEG does the work in this process (the child of thumbJPEG on Windows).
func makeThumbJPEG(p string) ([]byte, error) {
	img, err := shellThumb(p, 512)
	if err != nil {
		return nil, err
	}
	img = shrink(img, 512)
	var buf bytes.Buffer
	if err = jpeg.Encode(&buf, img, &jpeg.Options{Quality: 82}); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
