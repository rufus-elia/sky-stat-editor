package main

import (
	"crypto/rand"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

//go:embed ui
var uiFiles embed.FS

// version is set when a release is built. See .github/workflows/build.yml.
var version = "development build"

const gameFolder = "Trails in the Sky 1st Chapter"

type config struct {
	GamePath  string            `json:"gamePath,omitempty"`
	SavesPath string            `json:"savesPath,omitempty"`
	Backups   map[string]backup `json:"backups,omitempty"` // by save folder name
}

type app struct {
	mu      sync.Mutex
	dir     string
	cfg     config
	token   string
	host    string
	windows atomic.Int32
	seen    atomic.Bool
}

func (a *app) backupsDir() string { return filepath.Join(a.dir, "backups") }

func (a *app) saveSettings() error {
	b, err := json.MarshalIndent(a.cfg, "", "  ")
	if err != nil {
		return err
	}
	return writeFile(filepath.Join(a.dir, "settings.json"), b)
}

func clean(p string) string { return strings.Trim(strings.TrimSpace(p), `"`) }

// pacDirOf returns the folder with the game's tables, given the game folder or one inside it.
func pacDirOf(p string) string {
	if p = clean(p); p == "" {
		return ""
	}
	for _, d := range []string{filepath.Join(p, "pac", "steam"), filepath.Join(p, "steam"), p} {
		if _, err := os.Stat(filepath.Join(d, "table_en.pac")); err == nil {
			return d
		}
	}
	return ""
}

var libPath = regexp.MustCompile(`"path"\s+"([^"]+)"`)

func (a *app) findGame() string {
	for _, p := range []string{os.Getenv("SKYSTAT_GAME"), a.cfg.GamePath} {
		if d := pacDirOf(p); d != "" {
			return d
		}
	}
	roots := steamRoots()
	for _, r := range append([]string(nil), roots...) {
		b, err := os.ReadFile(filepath.Join(r, "steamapps", "libraryfolders.vdf"))
		if err != nil {
			continue
		}
		for _, m := range libPath.FindAllStringSubmatch(string(b), -1) {
			roots = append(roots, strings.ReplaceAll(m[1], `\\`, `\`))
		}
	}
	for _, r := range roots {
		if d := pacDirOf(filepath.Join(r, "steamapps", "common", gameFolder)); d != "" {
			return d
		}
	}
	return ""
}

// savesDirOf returns the savedata folder, given it or a folder above it.
func savesDirOf(p string) string {
	if p = clean(p); p == "" {
		return ""
	}
	for _, d := range []string{p, filepath.Join(p, "savedata"), filepath.Join(p, gameFolder, "savedata"), filepath.Join(p, "Falcom", gameFolder, "savedata")} {
		es, err := os.ReadDir(d)
		if err != nil {
			continue
		}
		if strings.EqualFold(filepath.Base(d), "savedata") {
			return d
		}
		for _, e := range es {
			if e.IsDir() && slotName.MatchString(e.Name()) {
				return d
			}
		}
	}
	return ""
}

func (a *app) findSaves() string {
	home, _ := os.UserHomeDir()
	for _, p := range []string{os.Getenv("SKYSTAT_SAVES"), a.cfg.SavesPath, savedGames(), filepath.Join(home, "Saved Games")} {
		if d := savesDirOf(p); d != "" {
			return d
		}
	}
	return ""
}

func friendly(err error) string {
	switch {
	case isLocked(err):
		return "The game or Steam is using this file. Close the game, then try again."
	case errors.Is(err, fs.ErrPermission):
		return "Windows blocked access to the file. Close the game and try again. If you use controlled folder access, allow this app in Windows Security."
	case errors.Is(err, fs.ErrNotExist):
		return "That save is no longer there."
	}
	s := err.Error()
	return strings.ToUpper(s[:1]) + s[1:] + "."
}

// state is everything the window shows, with one save opened: slot, or else the newest.
func (a *app) state(slot string) map[string]any {
	pac, dir := a.findGame(), a.findSaves()
	out := map[string]any{"appVersion": version, "backups": a.backupsDir(), "running": gameRunning(), "savesPath": dir,
		"gamePath":   strings.TrimSuffix(pac, filepath.Join(string(filepath.Separator), "pac", "steam")),
		"customGame": a.cfg.GamePath != "", "customSaves": a.cfg.SavesPath != ""}
	if pac == "" {
		out["missing"] = "game"
		return out
	}
	g, err := loadGame(pac)
	if err != nil {
		out["error"] = friendly(err)
		return out
	}
	out["gameVersion"], out["items"] = g.version, g.bag
	if dir == "" {
		out["missing"] = "saves"
		return out
	}
	list, err := a.listSaves(dir)
	if err != nil {
		out["error"] = friendly(err)
		return out
	}
	out["saves"] = list
	pick := ""
	for _, s := range list {
		if pick == "" || s.Slot == slot {
			pick = s.Slot
		}
	}
	if pick == "" {
		return out
	}
	if o, err := a.open(g, dir, pick); err != nil {
		out["open"] = map[string]any{"slot": pick, "error": friendly(err)}
	} else {
		out["open"] = o
	}
	return out
}

func (a *app) allowed(r *http.Request, token string) bool {
	return r.Host == a.host && token == a.token
}

func (a *app) api(fn func(r *http.Request, slot string) error) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !a.allowed(r, r.Header.Get("X-Token")) {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
		a.mu.Lock()
		defer a.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		slot := r.URL.Query().Get("slot")
		if fn != nil {
			if err := fn(r, slot); err != nil {
				w.WriteHeader(http.StatusBadRequest)
				json.NewEncoder(w).Encode(map[string]string{"error": friendly(err)})
				return
			}
		}
		json.NewEncoder(w).Encode(a.state(slot))
	}
}

// change is a new set of bonuses, amounts in the bag and enemy levels for one save.
type change struct {
	Hash    string        `json:"hash"`
	Bonus   map[int][]int `json:"bonus"` // by character ID
	Bag     map[int]int   `json:"bag"`   // by item ID
	LevelUp *bool         `json:"levelUp"`
}

func readChange(r *http.Request) (c change, bonus map[int]bonuses, err error) {
	bonus = map[int]bonuses{}
	if err := json.NewDecoder(r.Body).Decode(&c); err != nil {
		return c, nil, errors.New("the changes could not be read")
	}
	for id, v := range c.Bonus {
		if len(v) != len(stats) {
			return c, nil, errors.New("the changes could not be read")
		}
		bonus[id] = bonuses(v)
	}
	return c, bonus, nil
}

func (a *app) routes() http.Handler {
	m := http.NewServeMux()
	sub, _ := fs.Sub(uiFiles, "ui")
	files := http.FileServer(http.FS(sub))
	m.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.Host != a.host {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		files.ServeHTTP(w, r)
	})
	m.HandleFunc("GET /api/state", a.api(nil))
	m.HandleFunc("POST /api/save", a.api(func(r *http.Request, slot string) error {
		c, bonus, err := readChange(r)
		if err != nil {
			return err
		}
		g, err := loadGame(a.findGame())
		if err != nil {
			return err
		}
		return a.edit(g, a.findSaves(), slot, c.Hash, bonus, c.Bag, c.LevelUp)
	}))
	m.HandleFunc("POST /api/restore", a.api(func(r *http.Request, slot string) error {
		c, _, err := readChange(r)
		if err != nil {
			return err
		}
		return a.restore(a.findSaves(), slot, c.Hash)
	}))
	m.HandleFunc("POST /api/path", a.api(func(r *http.Request, _ string) error {
		var b struct{ Game, Saves *string }
		json.NewDecoder(r.Body).Decode(&b)
		// An empty path goes back to finding the folder automatically.
		if b.Game != nil {
			if *b.Game = clean(*b.Game); *b.Game != "" && pacDirOf(*b.Game) == "" {
				return errors.New("no game files in that folder. Choose the one that contains sora_1st.exe")
			}
			a.cfg.GamePath = *b.Game
		}
		if b.Saves != nil {
			if *b.Saves = clean(*b.Saves); *b.Saves != "" && savesDirOf(*b.Saves) == "" {
				return errors.New("no saves in that folder. Choose the one named savedata")
			}
			a.cfg.SavesPath = *b.Saves
		}
		return a.saveSettings()
	}))
	m.HandleFunc("POST /api/open-backups", a.api(func(r *http.Request, _ string) error {
		if err := os.MkdirAll(a.backupsDir(), 0o755); err != nil {
			return err
		}
		return openFolder(a.backupsDir())
	}))
	// The screenshot the game stored with a save.
	m.HandleFunc("GET /shot", func(w http.ResponseWriter, r *http.Request) {
		slot := r.URL.Query().Get("slot")
		if !a.allowed(r, r.URL.Query().Get("t")) || !slotName.MatchString(slot) {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		a.mu.Lock()
		dir := a.findSaves()
		a.mu.Unlock()
		http.ServeFile(w, r, filepath.Join(dir, slot, "icon0.png"))
	})
	// Held open by the window, so the app knows when to quit.
	m.HandleFunc("GET /alive", func(w http.ResponseWriter, r *http.Request) {
		if !a.allowed(r, r.URL.Query().Get("t")) {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, ": ok\n\n")
		w.(http.Flusher).Flush()
		a.windows.Add(1)
		a.seen.Store(true)
		<-r.Context().Done()
		a.windows.Add(-1)
	})
	return m
}

func openWindow(url, dir string) {
	for _, root := range []string{os.Getenv("ProgramFiles(x86)"), os.Getenv("ProgramFiles"), os.Getenv("LocalAppData")} {
		for _, exe := range []string{`Microsoft\Edge\Application\msedge.exe`, `Google\Chrome\Application\chrome.exe`} {
			p := filepath.Join(root, exe)
			if _, err := os.Stat(p); root == "" || err != nil {
				continue
			}
			// A guest window never signs in, so Edge doesn't offer to sync a new profile.
			c := exec.Command(p, "--app="+url, "--guest", "--user-data-dir="+filepath.Join(dir, "browser"),
				"--disable-sync", "--no-first-run", "--no-default-browser-check", "--window-size=1320,860")
			if c.Start() == nil {
				go c.Wait()
				return
			}
		}
	}
	if err := exec.Command("rundll32", "url.dll,FileProtocolHandler", url).Start(); err != nil {
		alert("Could not open a browser window. Open this address yourself:\n\n" + url)
	}
}

func main() {
	base, err := os.UserConfigDir()
	if err != nil {
		alert("Could not find a place to keep backups: " + err.Error())
		return
	}
	a := &app{dir: filepath.Join(base, "SkyStatEditor")}
	if err := os.MkdirAll(a.dir, 0o755); err != nil {
		alert("Could not create the backup folder: " + err.Error())
		return
	}
	settings := filepath.Join(a.dir, "settings.json")
	if b, err := os.ReadFile(settings); err == nil && json.Unmarshal(b, &a.cfg) != nil {
		os.Rename(settings, filepath.Join(a.dir, "settings-unreadable.json"))
		a.cfg = config{}
	}
	k := make([]byte, 16)
	rand.Read(k)
	a.token = hex.EncodeToString(k)
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		alert("Could not start: " + err.Error())
		return
	}
	a.host = l.Addr().String()
	url := "http://" + a.host + "/#" + a.token
	if os.Getenv("SKYSTAT_NOOPEN") != "" {
		fmt.Println(url)
	} else {
		cache, err := os.UserCacheDir()
		if err != nil {
			cache = base
		}
		openWindow(url, filepath.Join(cache, "SkyStatEditor"))
	}
	go func() {
		idle := 0
		for range time.Tick(time.Second) {
			if a.windows.Load() > 0 {
				idle = 0
			} else if idle++; (a.seen.Load() && idle > 6) || idle > 180 {
				a.mu.Lock() // let a save in progress finish
				os.Exit(0)
			}
		}
	}()
	http.Serve(l, a.routes())
}
