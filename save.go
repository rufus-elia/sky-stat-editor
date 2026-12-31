package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash/crc32"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/klauspost/compress/zstd"
)

// A save folder holds user.dat, detail.json and icon0.png. Only user.dat is ever changed.
// It is one zstd frame that unpacks to a fixed size (a file of exactly that size counts as
// unpacked already):
//
//	0x000000  u32 version, u32 always 2, u32 checksum of everything after it
//	0x00000C  story flags, one bit each
//	0x1022F0  100 character records of 664 bytes, found by the ID at their start
//	0x11671C  the bag: a u16 count and u16 marks for each item ID
const (
	payloadSize = 0x1F4008
	flagsAt     = 0x0C
	recordsAt   = 0x1022F0
	recordSize  = 0x298
	recordCount = 100

	bagAt   = 0x11671C
	bagSize = 5000 // item IDs this app looks at. The highest in the game is 4471
	hadIt   = 1    // the mark an item gets the first time it goes into the bag

	slotsAt, slotCount = 0x22C, 6  // quartz someone wears, in a character record
	gearAt, gearCount  = 0x25C, 10 // and what they have equipped: weapon, armor, shoes, two accessories, outfit

	curHP, maxHP = 0x0C, 0x10

	// levelUp is the flag of "Enemy Level +50" in New Game+. The title menu sets it, and the only thing
	// that reads it is the function that works out an enemy's level (sora_1st.exe 1.08, 0xdfb81). The
	// final battle also asks for it before it unlocks Golden Wings (battle/btl_EV_04_111_03).
	levelUp = 308
)

var (
	errStale   = errors.New("this save changed while the app was open. It has been loaded again, so make your changes once more")
	errNotSave = errors.New("this save is damaged, or it comes from a version of the game this app doesn't know")
	errNoFit   = errors.New("the stats in this save don't match the game files on this PC, so it can't be edited safely. A newer game version or a mod that changes stats can cause this")
	slotName   = regexp.MustCompile(`^save\d{3}$`)

	// frameStart opens every user.dat the game writes. It includes the unpacked size, and the
	// game doesn't load a file without it (sora_1st.exe 1.06.3, function at 0x56f810).
	frameStart = []byte{0x28, 0xB5, 0x2F, 0xFD, 0xA0, 0x08, 0x40, 0x1F, 0x00}
)

// checksum is the game's own CRC32. It starts from the number of bytes covered.
func checksum(p []byte) uint32 {
	return ^crc32.Update(^uint32(len(p)-12), crc32.IEEETable, p[12:])
}

func unpack(b []byte) ([]byte, error) {
	p := b
	if len(b) != payloadSize {
		d, err := zstd.NewReader(nil, zstd.WithDecoderConcurrency(1), zstd.WithDecoderMaxMemory(64<<20))
		if err != nil {
			return nil, err
		}
		defer d.Close()
		if p, err = d.DecodeAll(b, make([]byte, 0, payloadSize)); err != nil {
			return nil, errNotSave
		}
	}
	if len(p) != payloadSize || le.Uint32(p[4:]) != 2 || le.Uint32(p[8:]) != checksum(p) {
		return nil, errNotSave
	}
	return p, nil
}

func pack(p []byte) ([]byte, error) {
	e, err := zstd.NewWriter(nil, zstd.WithEncoderCRC(false), zstd.WithEncoderConcurrency(1), zstd.WithEncoderLevel(zstd.SpeedBestCompression))
	if err != nil {
		return nil, err
	}
	defer e.Close()
	b := e.EncodeAll(p, nil)
	if back, err := unpack(b); err != nil || !bytes.Equal(back, p) || !bytes.HasPrefix(b, frameStart) || len(b) >= payloadSize {
		return nil, errors.New("internal check failed: the save did not pack correctly")
	}
	return b, nil
}

// records returns the party members' records, which share memory with p.
func records(p []byte) map[int][]byte {
	out := map[int][]byte{}
	for i := 0; i < recordCount; i++ {
		r := p[recordsAt+i*recordSize:][:recordSize]
		if id := le.Uint32(r); id < partySize && out[int(id)] == nil {
			out[int(id)] = r
		}
	}
	return out
}

func readBonus(r []byte) (b bonuses) {
	for i, s := range stats {
		b[i] = int(int32(le.Uint32(r[s.bonus:])))
	}
	return b
}

// fits reports whether the game files explain the stats in a save. If they explain nobody's,
// the numbers are probably not where this app looks for them.
func (g *gameData) fits(p []byte) bool {
	for c, r := range records(p) {
		ok, b, ps := true, readBonus(r), g.partsOf(r, c)
		for i, s := range stats[:5] { // the others can include passing effects
			ok = ok && int(le.Uint32(r[s.total:])) == ps[i].total(b[i])
		}
		if ok {
			return true
		}
	}
	return false
}

func hasLevelUp(p []byte) bool { return p[flagsAt+levelUp/8]>>(levelUp%8)&1 == 1 }

func inBag(p []byte, id int) int { return int(le.Uint16(p[bagAt+4*id:])) }

// worn counts what characters have in their orbments and equipped. It isn't in the bag.
func worn(p []byte) map[int]int {
	out := map[int]int{}
	for i := 0; i < recordCount; i++ {
		r := p[recordsAt+i*recordSize:][:recordSize]
		if id := le.Uint32(r); id == 0xFFFF || id == 100 || id == 101 {
			continue // empty, or Kurt and Anelace, whose things never were the player's
		}
		for k := 0; k < slotCount; k++ {
			out[int(le.Uint32(r[slotsAt+4*k:]))]++
		}
		for k := 0; k < gearCount; k++ {
			out[int(le.Uint32(r[gearAt+4*k:]))]++
		}
	}
	return out
}

// putItem changes how many of an item are in the bag, as the game's own item_add does
// (sora_1st.exe 1.06.3).
func (g *gameData) putItem(p []byte, id, n int) error {
	for _, x := range g.bag {
		if x.ID != id {
			continue
		}
		if n < 0 || n > x.Max {
			return fmt.Errorf("the amount of %s must be from 0 to %d", x.Name, x.Max)
		}
		e := p[bagAt+4*id:]
		if n == inBag(p, id) {
			return nil
		}
		le.PutUint16(e, uint16(n))
		if n > 0 {
			le.PutUint16(e[2:], le.Uint16(e[2:])|hadIt)
		}
		return nil
	}
	return errors.New("the app can't change the amount of that item")
}

// build returns a copy of p with new bonuses, amounts in the bag, and enemy levels, and changes the
// totals to match as the game does. up is nil if the enemy levels stay as they are.
func (g *gameData) build(p []byte, bonus map[int]bonuses, bag map[int]int, up *bool) ([]byte, error) {
	out := bytes.Clone(p)
	recs := records(out)
	for c, b := range bonus {
		r := recs[c]
		if r == nil {
			return nil, errors.New("this save doesn't have that character")
		}
		was, ps := readBonus(r), g.partsOf(r, c)
		for i, s := range stats {
			if b[i] == was[i] {
				continue
			}
			if err := inRange(s, b[i]); err != nil {
				return nil, err
			}
			le.PutUint32(r[s.bonus:], uint32(b[i]))
			// Some totals also hold a passing effect, such as 100,000 ACC. That stays in.
			t := int(le.Uint32(r[s.total:])) + ps[i].total(b[i]) - ps[i].total(was[i])
			le.PutUint32(r[s.total:], uint32(max(t, 0)))
		}
		if b[0] != was[0] && le.Uint32(r[curHP:]) > le.Uint32(r[maxHP:]) {
			copy(r[curHP:curHP+4], r[maxHP:maxHP+4])
		}
	}
	for id, n := range bag {
		if err := g.putItem(out, id, n); err != nil {
			return nil, err
		}
	}
	if up != nil {
		if out[flagsAt+levelUp/8] &^= 1 << (levelUp % 8); *up {
			out[flagsAt+levelUp/8] |= 1 << (levelUp % 8)
		}
	}
	le.PutUint32(out[8:], checksum(out))
	return out, nil
}

// backup remembers the file this app replaced in a save folder.
type backup struct {
	Edited   string `json:"edited"`   // SHA-256 of the user.dat this app wrote
	Original string `json:"original"` // and of the one it replaced
	Folder   string `json:"folder"`   // where the original is kept, inside the backups folder
}

func hashOf(b []byte) string { h := sha256.Sum256(b); return hex.EncodeToString(h[:]) }

type saveInfo struct {
	Slot       string `json:"slot"`
	Title      string `json:"title"`
	Place      string `json:"place"`
	Difficulty string `json:"difficulty"`
	Time       string `json:"time"`     // local time as the game shows it, 2006-01-02T15:04:05
	Playtime   string `json:"playtime"` // hours:minutes, such as 28:59
	Stamp      string `json:"stamp"`    // changes whenever the file does
	Edited     bool   `json:"edited"`   // still holds what this app wrote
}

var (
	difficulty = regexp.MustCompile(`\s*\[([^\]]+)\]\s*$`)
	playtime   = regexp.MustCompile(`(\d{3,}):(\d{2}):\d{2}`)
)

func tidy(s string) string { return strings.Join(strings.Fields(s), " ") }

func readInfo(dir string) (saveInfo, error) {
	i := saveInfo{Slot: filepath.Base(dir)}
	st, err := os.Stat(filepath.Join(dir, "user.dat"))
	if err != nil {
		return i, err
	}
	i.Stamp = fmt.Sprintf("%x-%x", st.ModTime().UnixNano(), st.Size())
	t := st.ModTime()
	var d struct {
		Time                    struct{ Year, Month, Day, Hour, Minute, Second int }
		Title, Subtitle, Detail string
	}
	if b, err := os.ReadFile(filepath.Join(dir, "detail.json")); err == nil && json.Unmarshal(bytes.TrimPrefix(b, []byte("\ufeff")), &d) == nil {
		if d.Time.Year > 0 {
			t = time.Date(d.Time.Year, time.Month(d.Time.Month), d.Time.Day, d.Time.Hour, d.Time.Minute, d.Time.Second, 0, time.Local)
		}
		i.Title, i.Place = tidy(d.Title), tidy(d.Subtitle)
		if m := difficulty.FindStringSubmatchIndex(i.Title); m != nil {
			i.Title, i.Difficulty = i.Title[:m[0]], i.Title[m[2]:m[3]]
		}
		if m := playtime.FindStringSubmatch(d.Detail); m != nil {
			h, _ := strconv.Atoi(m[1])
			i.Playtime = fmt.Sprintf("%d:%s", h, m[2])
		}
	}
	i.Time = t.Format("2006-01-02T15:04:05")
	return i, nil
}

// listSaves returns every save slot, newest first.
func (a *app) listSaves(dir string) ([]saveInfo, error) {
	es, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	out := []saveInfo{}
	for _, e := range es {
		if !e.IsDir() || !slotName.MatchString(e.Name()) {
			continue
		}
		i, err := readInfo(filepath.Join(dir, e.Name()))
		if err != nil {
			continue
		}
		if bk, ok := a.cfg.Backups[i.Slot]; ok {
			b, err := os.ReadFile(filepath.Join(dir, i.Slot, "user.dat"))
			i.Edited = err == nil && hashOf(b) == bk.Edited
		}
		out = append(out, i)
	}
	sort.SliceStable(out, func(x, y int) bool { return out[x].Time > out[y].Time })
	return out, nil
}

type member struct {
	ID    int               `json:"id"`
	Level int               `json:"level"`
	Bonus bonuses           `json:"bonus"` // in the save now
	Orig  bonuses           `json:"orig"`  // before this app changed it
	Parts [len(stats)]parts `json:"parts"`
}

// stock is how many of one item a save has.
type stock struct {
	ID   int `json:"id"`
	Bag  int `json:"bag"`  // in the bag now
	Orig int `json:"orig"` // before this app changed it
	Worn int `json:"worn"` // in orbments and equipped
}

type openSave struct {
	Slot    string   `json:"slot"`
	Hash    string   `json:"hash"` // of the file these values came from
	Edited  bool     `json:"edited"`
	Members []member `json:"members"`
	Bag     []stock  `json:"bag"`
	LevelUp bool     `json:"levelUp"`     // enemies are 50 levels higher
	OrigUp  bool     `json:"origLevelUp"` // and before this app changed it
}

// source is a save on disk together with the version of it from before any edits by this app.
type source struct {
	file, orig, payload []byte // user.dat now, user.dat before edits, and that one unpacked
	edited              bool
}

func (a *app) readSource(dir, slot string) (*source, error) {
	if !slotName.MatchString(slot) {
		return nil, errors.New("there is no such save")
	}
	b, err := os.ReadFile(filepath.Join(dir, slot, "user.dat"))
	if err != nil {
		return nil, err
	}
	s := &source{file: b, orig: b}
	if bk, ok := a.cfg.Backups[slot]; ok && bk.Edited == hashOf(b) {
		// Without a usable backup, the save counts as an original from here on.
		if o, err := os.ReadFile(filepath.Join(a.backupsDir(), filepath.Base(bk.Folder), "user.dat")); err == nil && hashOf(o) == bk.Original {
			s.orig, s.edited = o, true
		}
	}
	if s.payload, err = unpack(s.orig); err != nil {
		return nil, err
	}
	return s, nil
}

func (a *app) open(g *gameData, dir, slot string) (*openSave, error) {
	s, err := a.readSource(dir, slot)
	if err != nil {
		return nil, err
	}
	if !g.fits(s.payload) {
		return nil, errNoFit
	}
	now := s.payload
	if s.edited {
		if now, err = unpack(s.file); err != nil {
			return nil, err
		}
	}
	out := &openSave{Slot: slot, Hash: hashOf(s.file), Edited: s.edited, Members: []member{}, Bag: []stock{}, LevelUp: hasLevelUp(now), OrigUp: hasLevelUp(s.payload)}
	cur := records(now)
	for c, r := range records(s.payload) {
		if cur[c] == nil {
			return nil, errNotSave
		}
		out.Members = append(out.Members, member{c, int(le.Uint32(r[4:])), readBonus(cur[c]), readBonus(r), g.partsOf(r, c)})
	}
	sort.Slice(out.Members, func(x, y int) bool { return out.Members[x].ID < out.Members[y].ID })
	w := worn(now)
	for _, x := range g.bag {
		out.Bag = append(out.Bag, stock{x.ID, inBag(now, x.ID), inBag(s.payload, x.ID), w[x.ID]})
	}
	return out, nil
}

// edit writes new bonuses, amounts in the bag and enemy levels into a save. What isn't given goes back to its
// original. hash is the file the user was looking at.
func (a *app) edit(g *gameData, dir, slot, hash string, bonus map[int]bonuses, bag map[int]int, up *bool) error {
	s, err := a.readSource(dir, slot)
	if err != nil {
		return err
	}
	if hashOf(s.file) != hash {
		return errStale
	}
	if !g.fits(s.payload) {
		return errNoFit
	}
	next, err := g.build(s.payload, bonus, bag, up)
	if err != nil {
		return err
	}
	if bytes.Equal(next, s.payload) { // every value is back to its original
		return a.restore(dir, slot, hash)
	}
	b, err := pack(next)
	if err != nil {
		return err
	}
	bk := a.cfg.Backups[slot]
	if !s.edited {
		if bk.Folder, err = a.keep(filepath.Join(dir, slot), hash); err != nil {
			return fmt.Errorf("the save was not changed, because it could not be backed up: %w", err)
		}
		bk.Original = hash
	}
	bk.Edited = hashOf(b)
	return a.replace(dir, slot, s.file, b, &bk)
}

// restore puts back the file from before this app's edits.
func (a *app) restore(dir, slot, hash string) error {
	s, err := a.readSource(dir, slot)
	if err != nil {
		return err
	}
	if hashOf(s.file) != hash {
		return errStale
	}
	if !s.edited {
		return nil
	}
	return a.replace(dir, slot, s.file, s.orig, nil)
}

// keep copies a save folder into the backups folder and returns the copy's name.
func (a *app) keep(from, hash string) (string, error) {
	i, err := readInfo(from)
	if err != nil {
		return "", err
	}
	name := i.Slot + " " + strings.NewReplacer("T", " ", ":", ".").Replace(i.Time)
	to := filepath.Join(a.backupsDir(), name)
	for n := 2; n < 100; n++ {
		b, err := os.ReadFile(filepath.Join(to, "user.dat"))
		if err == nil && hashOf(b) == hash {
			return filepath.Base(to), nil // kept already
		}
		if os.IsNotExist(err) {
			break
		}
		to = filepath.Join(a.backupsDir(), fmt.Sprintf("%s (%d)", name, n))
	}
	if err := os.MkdirAll(to, 0o755); err != nil {
		return "", err
	}
	// user.dat goes last, so a folder that has it is complete.
	for _, f := range []string{"detail.json", "icon0.png", "user.dat"} {
		b, err := os.ReadFile(filepath.Join(from, f))
		if err != nil {
			if f != "user.dat" && os.IsNotExist(err) {
				continue
			}
			return "", err
		}
		if f == "user.dat" && hashOf(b) != hash {
			return "", errStale
		}
		if err := writeFile(filepath.Join(to, f), b); err != nil {
			return "", err
		}
	}
	return filepath.Base(to), nil
}

// replace swaps user.dat for new contents and records the backup that belongs to it.
func (a *app) replace(dir, slot string, old, b []byte, bk *backup) error {
	file := filepath.Join(dir, slot, "user.dat")
	was, had := a.cfg.Backups[slot]
	set := func(v backup, ok bool) error {
		if a.cfg.Backups == nil {
			a.cfg.Backups = map[string]backup{}
		}
		if delete(a.cfg.Backups, slot); ok {
			a.cfg.Backups[slot] = v
		}
		return a.saveSettings()
	}
	// The record is written first. It only counts once the file matches it.
	if bk != nil {
		if err := set(*bk, true); err != nil {
			set(was, had)
			return fmt.Errorf("the save was not changed, because the app could not store its settings: %w", err)
		}
	}
	if now, err := os.ReadFile(file); err != nil || !bytes.Equal(now, old) {
		set(was, had)
		return errStale
	}
	if err := writeFile(file, b); err != nil {
		set(was, had)
		return err
	}
	if bk == nil {
		if err := set(backup{}, false); err != nil {
			return fmt.Errorf("the save is back to its original, but the app could not store its settings: %w", err)
		}
	}
	return nil
}

// writeFile replaces a file in one step, so a crash never leaves half of one behind.
func writeFile(name string, b []byte) error {
	tmp := name + ".tmp"
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	_, err = f.Write(b)
	if err == nil {
		err = f.Sync()
	}
	if e := f.Close(); err == nil {
		err = e
	}
	if err == nil {
		var back []byte
		if back, err = os.ReadFile(tmp); err == nil && !bytes.Equal(back, b) {
			err = errors.New("the file did not read back correctly")
		}
	}
	if err == nil {
		err = os.Rename(tmp, name)
	}
	if err != nil {
		os.Remove(tmp)
	}
	return err
}
