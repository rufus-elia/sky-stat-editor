package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// The tests build a small game and save of their own, so no game files are needed.

type block struct {
	name string
	size int
	rows []func(r []byte, text func(string) uint64)
}

func fakeTable(b block) []byte {
	start := 8 + 80
	t := make([]byte, start+b.size*len(b.rows))
	copy(t, "#TBL")
	le.PutUint32(t[4:], 1)
	copy(t[8:], b.name)
	le.PutUint32(t[8+68:], uint32(start))
	le.PutUint32(t[8+72:], uint32(b.size))
	le.PutUint32(t[8+76:], uint32(len(b.rows)))
	var texts []byte
	base := len(t)
	for i, fill := range b.rows {
		fill(t[start+i*b.size:][:b.size], func(s string) uint64 {
			at := base + len(texts)
			texts = append(append(texts, s...), 0)
			return uint64(at)
		})
	}
	return append(t, texts...)
}

func fakePac(tables map[string][]byte) []byte {
	b := append([]byte("FPAC"), make([]byte, 12+32*len(tables))...)
	le.PutUint32(b[4:], uint32(len(tables)))
	i := 0
	for name, t := range tables {
		e := 16 + 32*i
		le.PutUint64(b[e+8:], uint64(len(b)))
		b = append(append(b, "table_en/"+name...), 0)
		le.PutUint64(b[e+16:], uint64(len(t)))
		le.PutUint64(b[e+24:], uint64(len(b)))
		b = append(b, t...)
		i++
	}
	return b
}

func putF32(b []byte, v float32) { le.PutUint32(b, math.Float32bits(v)) }

const (
	sword  = 500 // STR +50
	charm  = 700 // STR +10%, DEF -20%
	shield = 800 // DEF +30, HP +100
	boots  = 900 // SPD +5 and +40%, ACC +100, CRT +3, EVA +4, AEV +5
)

func fakeGame(t *testing.T) string {
	people := block{name: "NameTableData", size: 104}
	status := block{name: "StatusParam", size: 416}
	slots := block{name: "OrbmentSlotParam", size: 28}
	for c := 0; c < partySize; c++ {
		key := "chr" + string(rune('0'+c)) + "p"
		people.rows = append(people.rows, func(r []byte, text func(string) uint64) {
			le.PutUint16(r, uint16(c))
			le.PutUint64(r[0x40:], text(key))
		})
		status.rows = append(status.rows, func(r []byte, text func(string) uint64) {
			le.PutUint64(r, text(key))
			for i, s := range stats {
				le.PutUint32(r[s.base:], uint32(10*(i+1)+c))
				if s.growth != 0 {
					putF32(r[s.growth:], 1.7)
				}
			}
		})
		for k := 0; k < 6; k++ {
			slots.rows = append(slots.rows, func(r []byte, _ func(string) uint64) {
				le.PutUint32(r, uint32(c))
				le.PutUint16(r[8:], 100)
				le.PutUint16(r[10:], uint16(k+1))
			})
		}
	}
	item := func(id uint32, fill func(r []byte)) func([]byte, func(string) uint64) {
		return func(r []byte, _ func(string) uint64) { le.PutUint32(r, id); fill(r) }
	}
	thing := func(id uint32, name string, kind, tab byte, max int, effects ...uint32) func([]byte, func(string) uint64) {
		return func(r []byte, text func(string) uint64) {
			le.PutUint32(r, id)
			r[0x18], r[0x19] = kind, tab
			le.PutUint32(r[4:], 0xFFFF) // anyone can wear it
			le.PutUint32(r[0xB8:], uint32(max))
			le.PutUint64(r[0xC8:], text(name))
			for i, v := range effects { // an effect and what goes with it
				le.PutUint32(r[0x2C+4*i:], v)
			}
		}
	}
	gem := func(id uint32, name string, element, max int) func([]byte, func(string) uint64) {
		return func(r []byte, text func(string) uint64) {
			le.PutUint32(r, id)
			r[0x18] = quartzKind
			le.PutUint16(r[0x1E:], uint16(element))
			le.PutUint32(r[0xB8:], uint32(max))
			le.PutUint64(r[0xC8:], text(name))
		}
	}
	items := block{name: "ItemTableData", size: 232, rows: []func([]byte, func(string) uint64){
		gem(3700, "Defense 1", 1, 99), gem(3751, "Defense 3+", 1, 99), gem(4350, "Hidden Leaf", 7, 99),
		gem(4351, "Not one", 8, 99), gem(70000, "Out of the bag", 1, 99),
		thing(1600, "Silver Earrings ", accessoryKind, 11, 99, 1100, 75, 0, 0, 1046, 10, 20, 0, 1), thing(1701, "Green Sphere+", accessoryKind, 11, 99, 4321),
		thing(1820, "Regalia Garb", accessoryKind, 11, 99), thing(80, "U-Material", materialKind, 5, 9999), thing(2000, "Crisp Onion", materialKind, ingredientTab, 999),
		thing(2034, "Monster Meat", materialKind, ingredientTab, 999), thing(2053, "Salmon", materialKind, fishTab, 999), thing(1, "Tear Balm", 1, 1, 99),
		thing(1000, "Leather Vest", armorKind, 9, 99), thing(1116, "Strega-α", bootsKind, 10, 99),
		func(r []byte, text func(string) uint64) { // an outfit, which the app leaves alone
			thing(2500, "Casual Outfit", 15, 12, 1)(r, text)
			le.PutUint32(r[4:], 0)
		},
		item(sword, func(r []byte) { le.PutUint32(r[0x88:], 50) }),
		item(charm, func(r []byte) {
			le.PutUint16(r[0x2C:], 1004)
			le.PutUint32(r[0x30:], 10)
			le.PutUint16(r[0x3C:], 1010)
			le.PutUint32(r[0x40:], 20)
		}),
		item(shield, func(r []byte) { le.PutUint32(r[0x8C:], 30); le.PutUint32(r[0x80:], 100) }),
		item(boots, func(r []byte) {
			for at, v := range map[int]uint32{0xB0: 5, 0xA0: 100, 0xAC: 3, 0xA4: 4, 0xA8: 5, 0x30: 40, 0x70: 99} { // the 99 has no effect ID
				le.PutUint32(r[at:], v)
			}
			le.PutUint16(r[0x2C:], 1008)
		}),
	}}
	for i, fill := range items.rows { // boots only Estelle can wear, and what the vest and they add
		items.rows[i] = func(r []byte, text func(string) uint64) {
			switch fill(r, text); le.Uint32(r) {
			case 1000:
				le.PutUint32(r[0x8C:], 16)
				le.PutUint32(r[0x94:], 12)
			case 1116:
				le.PutUint32(r[4:], 0)
				le.PutUint32(r[0xB0:], 7)
			}
		}
	}
	text := block{name: "TextTableData", size: 16, rows: []func([]byte, func(string) uint64){
		func(r []byte, text func(string) uint64) {
			le.PutUint64(r, text("TXT_TITLE_PATCH_VER"))
			le.PutUint64(r[8:], text("Ver. 9.99"))
		},
	}}
	help := block{name: "SkillEffectHelpData", size: 88}
	for id, words := range map[uint16]string{1100: "Resist Poison (%d%%)", 1046: "Recover %d%% HP & EP/CP+%d before KO"} {
		help.rows = append(help.rows, func(r []byte, text func(string) uint64) {
			le.PutUint16(r, id)
			le.PutUint64(r[8:], text(words))
		})
	}
	dir := filepath.Join(t.TempDir(), "game", "pac", "steam")
	must(t, os.MkdirAll(dir, 0o755))
	must(t, os.WriteFile(filepath.Join(dir, "table_en.pac"), fakePac(map[string][]byte{
		"t_name.tbl": fakeTable(people), "t_status.tbl": fakeTable(status), "t_item.tbl": fakeTable(items),
		"t_orbment.tbl": fakeTable(slots), "t_text.tbl": fakeTable(text), "t_other.tbl": fakeTable(text), "t_itemhelp.tbl": fakeTable(help),
	}), 0o644))
	return dir
}

// fakePayload has the party in the order a real save does, with Estelle (0) geared up.
func fakePayload(t *testing.T, g *gameData) []byte {
	p := make([]byte, payloadSize)
	le.PutUint32(p, 6)
	le.PutUint32(p[4:], 2)
	for i := 0; i < recordCount; i++ {
		le.PutUint32(p[recordsAt+i*recordSize:], 0xFFFF)
	}
	for i, id := range []int{0, 1, 2, 3, 4, 6, 5, 7} {
		r := p[recordsAt+(i+1)*recordSize:][:recordSize]
		le.PutUint32(r, uint32(id))
		le.PutUint32(r[4:], 30)
		le.PutUint32(r[stats[1].other:], 7)
		if id == 0 {
			le.PutUint32(r[0x25C:], sword)
			le.PutUint32(r[0x260:], shield)
			le.PutUint32(r[0x264:], boots)
			le.PutUint32(r[0x22C:], charm)
			le.PutUint32(r[0x244:], 1)
			le.PutUint32(r[0x248:], 1)
			le.PutUint32(r[stats[0].bonus:], 320)
		}
		b, ps := readBonus(r), g.partsOf(r, id)
		for k, s := range stats {
			le.PutUint32(r[s.total:], uint32(ps[k].total(b[k])))
		}
		copy(r[curHP:curHP+4], r[maxHP:maxHP+4])
	}
	for i := recordsAt + 200*recordSize; i < recordsAt+300*recordSize; i++ {
		p[i] = byte(i * 7)
	}
	le.PutUint32(p[8:], checksum(p))
	return p
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

type world struct {
	*app
	t     *testing.T
	g     *gameData
	saves string
}

func newWorld(t *testing.T) *world {
	g, err := loadGame(fakeGame(t))
	must(t, err)
	w := &world{app: &app{dir: t.TempDir()}, t: t, g: g, saves: filepath.Join(t.TempDir(), "savedata")}
	w.put("save003", fakePayload(t, g), "2026-12-24T20:01")
	return w
}

func (w *world) put(slot string, p []byte, when string) {
	d := filepath.Join(w.saves, slot)
	must(w.t, os.MkdirAll(d, 0o755))
	b, err := pack(p)
	must(w.t, err)
	must(w.t, os.WriteFile(filepath.Join(d, "user.dat"), b, 0o644))
	at, err := time.Parse("2006-01-02T15:04", when)
	must(w.t, err)
	detail, _ := json.Marshal(map[string]any{
		"Time": map[string]int{"year": at.Year(), "month": int(at.Month()), "day": at.Day(), "hour": at.Hour(), "minute": at.Minute(), "second": 9},
		// The game pads its text with wide spaces.
		"title": "Chapter 2 - Madrigal of the White Flower\u3000 [Nightmare]", "subtitle": "Jenis Royal Academy", "detail": "\n  Playtime\u3000\u3000 028:59:50",
	})
	must(w.t, os.WriteFile(filepath.Join(d, "detail.json"), detail, 0o644))
	must(w.t, os.WriteFile(filepath.Join(d, "icon0.png"), []byte("picture of "+slot+when), 0o644))
}

func (w *world) file(slot string) []byte {
	b, err := os.ReadFile(filepath.Join(w.saves, slot, "user.dat"))
	must(w.t, err)
	return b
}

func (w *world) look(slot string) *openSave {
	w.t.Helper()
	o, err := w.open(w.g, w.saves, slot)
	must(w.t, err)
	return o
}

func (w *world) set(slot string, bonus map[int]bonuses) error {
	return w.edit(w.g, w.saves, slot, w.look(slot).Hash, bonus, nil, nil)
}

func TestFormula(t *testing.T) {
	w := newWorld(t)
	if w.g.version != "Ver. 9.99" {
		t.Errorf("game version %q", w.g.version)
	}
	// Level 30 gains 51 (1.7 x 30).
	ps := w.look("save003").Members[0].Parts
	want := [10]parts{
		{10 + 51 + 100, 0, 99999, 99999},
		{20 + 51 + 7 + 50, 10, 9999, 9999},
		{30 + 51 + 30, -20, 9999, 9999},
		{40 + 51 + 1 + 2, 0, 9999, 9999}, // two opened slots
		{50 + 51, 0, 9999, 9999},
		{60 + 51 + 5, 40, 999, 999},
		{70 + 100, 0, 999, 999},
		{80 + 3, 0, 999, 999},
		{90 + 4, 0, 999, 999},
		{100 + 5, 0, 999, math.MaxInt32},
	}
	if ps != want {
		t.Errorf("parts %v, want %v", ps, want)
	}
	for _, c := range []struct{ stat, bonus, want int }{{0, 320, 481}, {1, 0, 140}, {1, 5, 146}, {2, 0, 89}, {2, 4, 92}, {1, 9999, 9999}, {0, 99999, 99999},
		{5, 0, 162}, {5, 10, 176}, {5, 999, 999}, {7, 17, 100}, {8, 999, 999}, {9, 999, 1104}} {
		if got := ps[c.stat].total(c.bonus); got != c.want {
			t.Errorf("%s with %d: %d, want %d", stats[c.stat].name, c.bonus, got, c.want)
		}
	}
}

func TestEditAndRestore(t *testing.T) {
	w := newWorld(t)
	before := w.file("save003")
	must(t, w.set("save003", map[int]bonuses{0: {360, 2, 2, 2, 2}, 7: {0, 0, 0, 0, 50}}))

	old, _ := unpack(before)
	now, err := unpack(w.file("save003"))
	must(t, err)
	allowed := map[int]bool{8: true, 9: true, 10: true, 11: true}
	for _, slot := range []int{1, 8} {
		for _, s := range stats {
			for i := 0; i < 4; i++ {
				allowed[recordsAt+slot*recordSize+s.bonus+i], allowed[recordsAt+slot*recordSize+s.total+i] = true, true
			}
		}
	}
	for i := range old {
		if old[i] != now[i] && !allowed[i] {
			t.Fatalf("byte %#x changed", i)
		}
	}
	o := w.look("save003")
	if !o.Edited || o.Members[0].Bonus != (bonuses{360, 2, 2, 2, 2}) || o.Members[0].Orig != (bonuses{320, 0, 0, 0, 0}) || o.Members[7].Bonus != (bonuses{0, 0, 0, 0, 50}) {
		t.Fatalf("after editing: %+v", o)
	}
	if !w.g.fits(now) || int(le.Uint32(records(now)[0][stats[1].total:])) != 143 {
		t.Error("the totals don't follow the new bonuses")
	}
	list, err := w.listSaves(w.saves)
	must(t, err)
	if len(list) != 1 || !list[0].Edited {
		t.Errorf("list after editing: %+v", list)
	}
	kept := filepath.Join(w.backupsDir(), "save003 2026-12-24 20.01.09")
	for _, f := range []string{"user.dat", "detail.json", "icon0.png"} {
		if _, err := os.Stat(filepath.Join(kept, f)); err != nil {
			t.Error(err)
		}
	}

	must(t, w.restore(w.saves, "save003", o.Hash))
	if !bytes.Equal(w.file("save003"), before) {
		t.Error("restoring did not bring back the exact file")
	}
	if o := w.look("save003"); o.Edited || len(w.cfg.Backups) != 0 {
		t.Error("still marked as edited after restoring")
	}
	if es, _ := os.ReadDir(filepath.Join(w.saves, "save003")); len(es) != 3 {
		t.Error("something was left behind in the save folder")
	}
}

func TestCookingStats(t *testing.T) {
	w := newWorld(t)
	before := w.file("save003")
	old, _ := unpack(before)
	must(t, w.set("save003", map[int]bonuses{0: {320, 0, 0, 0, 0, 50, 30, 17, 40, 100}}))
	now, _ := unpack(w.file("save003"))
	r, was := records(now)[0], records(old)[0]
	for i, want := range []struct{ at, bonus, total, sum int }{
		{0x108, 50, 0x34, 232}, {0x10C, 30, 0x60, 200}, {0x110, 17, 0x6C, 100}, {0x114, 40, 0x64, 134}, {0x118, 100, 0x68, 205},
	} {
		if b, s := int(le.Uint32(r[want.at:])), int(le.Uint32(r[want.total:])); b != want.bonus || s != want.sum {
			t.Errorf("%s: bonus %d and total %d, want %d and %d", stats[5+i].name, b, s, want.bonus, want.sum)
		}
	}
	if !bytes.Equal(r[:0x34], was[:0x34]) || !bytes.Equal(r[0x9C:0x108], was[0x9C:0x108]) {
		t.Error("the droplet stats changed too")
	}
	must(t, w.restore(w.saves, "save003", w.look("save003").Hash))
	if !bytes.Equal(w.file("save003"), before) {
		t.Error("not restored exactly")
	}
}

func TestBag(t *testing.T) {
	w := newWorld(t)
	p := fakePayload(t, w.g)
	put := func(id, n, marks int) {
		le.PutUint16(p[bagAt+4*id:], uint16(n))
		le.PutUint16(p[bagAt+4*id+2:], uint16(marks))
	}
	put(3700, 3, 3)
	put(4350, 0, 2)                                           // seen in a shop, never had
	le.PutUint32(p[recordsAt+1*recordSize+slotsAt+4:], 3700)  // Estelle wears one
	le.PutUint32(p[recordsAt+20*recordSize:], 117)            // so does someone a mod brings
	le.PutUint32(p[recordsAt+20*recordSize+slotsAt:], 3700)   //
	le.PutUint32(p[recordsAt+21*recordSize+slotsAt+8:], 3751) // an empty record doesn't count
	put(1600, 2, 3)
	put(2000, 40, 11)
	put(1000, 5, 3)
	le.PutUint32(p[recordsAt+20*recordSize+gearAt+4:], 1000)  // that someone wears the vest
	le.PutUint32(p[recordsAt+1*recordSize+gearAt+12:], 1600)  // Estelle wears two of these
	le.PutUint32(p[recordsAt+1*recordSize+gearAt+16:], 1600)  //
	le.PutUint32(p[recordsAt+20*recordSize+gearAt+16:], 1600) // and that someone one
	le.PutUint32(p[recordsAt+22*recordSize:], 101)            // Anelace's own doesn't count
	le.PutUint32(p[recordsAt+22*recordSize+gearAt+12:], 1820) //
	le.PutUint32(p[8:], checksum(p))
	w.put("save003", p, "2026-12-24T20:01")
	before := w.file("save003")

	o := w.look("save003")
	gems := func(o *openSave) []stock { return o.Bag[:3] }
	want := []stock{{3700, 3, 3, 2}, {3751, 0, 0, 0}, {4350, 0, 0, 0}, {1600, 2, 2, 3}, {1701, 0, 0, 0}, {1820, 0, 0, 0}, {2000, 40, 40, 0}, {2034, 0, 0, 0}, {2053, 0, 0, 0}, {1000, 5, 5, 1}, {1116, 0, 0, 0}}
	if !slices.Equal(o.Bag, want) {
		t.Fatalf("%+v", o.Bag)
	}
	for name, bag := range map[string]map[int]int{"negative": {3700: -1}, "too many": {3700: 100}, "a sword": {sword: 1}, "unknown": {4351: 1}, "far off": {70000: 1}, "a medicine": {1: 5}, "U-Material": {80: 5}, "too many onions": {2000: 1000}, "too many earrings": {1600: 100}, "an outfit": {2500: 1}, "too many vests": {1000: 100}, "one of two": {3751: 5, 4350: 1000}} {
		if err := w.edit(w.g, w.saves, "save003", o.Hash, nil, bag, nil); err == nil || !bytes.Equal(w.file("save003"), before) {
			t.Errorf("%s was accepted", name)
		}
	}
	must(t, w.edit(w.g, w.saves, "save003", o.Hash, nil, map[int]int{3700: 0, 3751: 99, 4350: 7, 1600: 0, 1820: 1, 2000: 999, 2034: 12, 1000: 98, 1116: 4}, nil))
	now, err := unpack(w.file("save003"))
	must(t, err)
	put(3700, 0, 3) // still marked as one the player had
	put(3751, 99, 1)
	put(4350, 7, 3)
	put(1600, 0, 3)
	put(1820, 1, 1)
	put(2000, 999, 11)
	put(2034, 12, 1)
	put(1000, 98, 3)
	put(1116, 4, 1)
	le.PutUint32(p[8:], checksum(p))
	if !bytes.Equal(now, p) {
		t.Error("something else than the amounts changed")
	}
	if o = w.look("save003"); !o.Edited || !slices.Equal(gems(o), []stock{{3700, 0, 3, 2}, {3751, 99, 0, 0}, {4350, 7, 0, 0}}) {
		t.Errorf("%+v", o.Bag)
	}
	// Both kinds of changes in one save, and back by hand.
	same := map[int]int{3700: 3, 3751: 0, 4350: 0}
	must(t, w.edit(w.g, w.saves, "save003", o.Hash, map[int]bonuses{0: {500}}, same, nil))
	if o = w.look("save003"); o.Bag[1].Bag != 0 || o.Members[0].Bonus[0] != 500 {
		t.Errorf("%+v", o)
	}
	must(t, w.edit(w.g, w.saves, "save003", o.Hash, map[int]bonuses{0: o.Members[0].Orig}, same, nil))
	if !bytes.Equal(w.file("save003"), before) || w.look("save003").Edited {
		t.Error("not back to the original file")
	}
}

func TestEnemyLevels(t *testing.T) {
	w := newWorld(t)
	before := w.file("save003")
	p, _ := unpack(before)
	on, off := true, false
	if o := w.look("save003"); o.LevelUp || o.OrigUp {
		t.Fatal("on in a new save")
	}
	must(t, w.edit(w.g, w.saves, "save003", w.look("save003").Hash, nil, nil, &on))
	now, err := unpack(w.file("save003"))
	must(t, err)
	p[0x32] |= 0x10 // flag 308
	le.PutUint32(p[8:], checksum(p))
	if o := w.look("save003"); !bytes.Equal(now, p) || !o.LevelUp || o.OrigUp || !o.Edited {
		t.Fatalf("%+v", o)
	}
	// Off again is the original file. Without a word about it, too.
	must(t, w.edit(w.g, w.saves, "save003", w.look("save003").Hash, nil, nil, &off))
	if !bytes.Equal(w.file("save003"), before) || w.look("save003").Edited {
		t.Error("not back to the original file")
	}
	// A save that has it from New Game+ keeps it, and it can be taken away.
	w.put("save004", p, "2026-12-31T18:00")
	must(t, w.set("save004", map[int]bonuses{0: {500}}))
	if o := w.look("save004"); !o.LevelUp || !o.OrigUp {
		t.Errorf("%+v", o)
	}
	must(t, w.edit(w.g, w.saves, "save004", w.look("save004").Hash, nil, nil, &off))
	if o := w.look("save004"); o.LevelUp || !o.OrigUp {
		t.Errorf("%+v", o)
	}
}

func TestItems(t *testing.T) {
	g, err := loadGame(fakeGame(t))
	must(t, err)
	want := []item{
		{3700, "Defense 1", "quartz", "Earth", 99, ""}, {3751, "Defense 3+", "quartz", "Earth", 99, ""}, {4350, "Hidden Leaf", "quartz", "Mirage", 99, ""},
		{1600, "Silver Earrings", "accessories", "Against ailments", 99, "Resist Poison (75%), Recover 10% HP & EP/CP+20 before KO"},
		{1701, "Green Sphere+", "accessories", "Spheres", 99, ""}, {1820, "Regalia Garb", "accessories", "Others", 99, ""},
		{2000, "Crisp Onion", "ingredients", "Groceries", 999, ""}, {2034, "Monster Meat", "ingredients", "From monsters", 999, ""}, {2053, "Salmon", "ingredients", "Fish", 999, ""},
		{1000, "Leather Vest", "armor", "Armor", 99, "DEF+16, ADF+12"}, {1116, "Strega-α", "armor", "Boots", 99, "SPD+7. Only for Estelle"},
	}
	if !slices.Equal(g.bag, want) {
		t.Errorf("%+v", g.bag)
	}
}

func TestPassingEffectsStay(t *testing.T) {
	w := newWorld(t)
	p := fakePayload(t, w.g)
	r := records(p)[0]
	le.PutUint32(r[0x60:], le.Uint32(r[0x60:])+100000)
	le.PutUint32(p[8:], checksum(p))
	w.put("save004", p, "2026-12-24T10:00")
	must(t, w.set("save004", map[int]bonuses{0: {320, 0, 0, 0, 0, 0, 25}}))
	now, _ := unpack(w.file("save004"))
	if got := le.Uint32(records(now)[0][0x60:]); got != 100195 {
		t.Errorf("ACC total %d, want 100195", got)
	}
}

func TestEditingAgainKeepsTheFirstOriginal(t *testing.T) {
	w := newWorld(t)
	before := w.file("save003")
	must(t, w.set("save003", map[int]bonuses{0: {500, 0, 0, 0, 0}}))
	must(t, w.set("save003", map[int]bonuses{0: {900, 9, 0, 0, 0}, 1: {0, 0, 0, 40, 0}}))
	if o := w.look("save003"); o.Members[0].Orig[0] != 320 || o.Members[0].Bonus[0] != 900 || o.Members[1].Bonus[3] != 40 {
		t.Fatalf("%+v", o)
	}
	if es, _ := os.ReadDir(w.backupsDir()); len(es) != 1 {
		t.Errorf("%d backups, want 1", len(es))
	}
	// The app starts again and still knows.
	again := &app{dir: w.dir}
	b, err := os.ReadFile(filepath.Join(w.dir, "settings.json"))
	must(t, err)
	must(t, json.Unmarshal(b, &again.cfg))
	w.app = again
	if !w.look("save003").Edited {
		t.Error("forgotten after a restart")
	}
	// Setting every value back by hand is the same as restoring.
	must(t, w.set("save003", map[int]bonuses{0: {320, 0, 0, 0, 0}, 1: {}}))
	if !bytes.Equal(w.file("save003"), before) || w.look("save003").Edited {
		t.Error("back at the original values, but not the original file")
	}
}

func TestGameSavesOverAnEdit(t *testing.T) {
	w := newWorld(t)
	must(t, w.set("save003", map[int]bonuses{0: {500, 0, 0, 0, 0}}))
	seen := w.look("save003").Hash
	p, _ := unpack(w.file("save003"))
	p[0x500] ^= 1
	le.PutUint32(p[8:], checksum(p))
	w.put("save003", p, "2026-12-24T23:30")

	if err := w.edit(w.g, w.saves, "save003", seen, map[int]bonuses{0: {1, 0, 0, 0, 0}}, nil, nil); !errors.Is(err, errStale) {
		t.Errorf("wrote over a newer save: %v", err)
	}
	if err := w.restore(w.saves, "save003", seen); !errors.Is(err, errStale) {
		t.Errorf("restored over a newer save: %v", err)
	}
	o := w.look("save003")
	if o.Edited || o.Members[0].Orig[0] != 500 {
		t.Fatalf("the newer save should count as an original: %+v", o)
	}
	newer := w.file("save003")
	must(t, w.set("save003", map[int]bonuses{0: {700, 0, 0, 0, 0}}))
	must(t, w.restore(w.saves, "save003", w.look("save003").Hash))
	if !bytes.Equal(w.file("save003"), newer) {
		t.Error("restoring went back to the wrong save")
	}
	if es, _ := os.ReadDir(w.backupsDir()); len(es) != 2 {
		t.Errorf("%d backups, want 2", len(es))
	}
}

func TestMissingBackup(t *testing.T) {
	w := newWorld(t)
	must(t, w.set("save003", map[int]bonuses{0: {500, 0, 0, 0, 0}}))
	must(t, os.RemoveAll(w.backupsDir()))
	if o := w.look("save003"); o.Edited || o.Members[0].Orig[0] != 500 {
		t.Errorf("%+v", o)
	}
	must(t, w.set("save003", map[int]bonuses{0: {600, 0, 0, 0, 0}}))
}

func TestNoBackupNoEdit(t *testing.T) {
	w := newWorld(t)
	before := w.file("save003")
	must(t, os.WriteFile(w.backupsDir(), []byte("in the way"), 0o644))
	if err := w.set("save003", map[int]bonuses{0: {500, 0, 0, 0, 0}}); err == nil {
		t.Error("edited without a backup")
	}
	if !bytes.Equal(w.file("save003"), before) {
		t.Error("the save changed")
	}
}

func TestFailedWriteChangesNothing(t *testing.T) {
	w := newWorld(t)
	block := filepath.Join(w.saves, "save003", "user.dat.tmp")
	try := func(what string) {
		t.Helper()
		before, was := w.file("save003"), w.look("save003")
		must(t, os.MkdirAll(filepath.Join(block, "x"), 0o755))
		if err := w.set("save003", map[int]bonuses{0: {777, 0, 0, 0, 0}}); err == nil {
			t.Errorf("%s: no error", what)
		}
		must(t, os.RemoveAll(block))
		if now := w.look("save003"); !bytes.Equal(w.file("save003"), before) || now.Edited != was.Edited || now.Members[0] != was.Members[0] {
			t.Errorf("%s: something changed", what)
		}
	}
	try("first edit")
	must(t, w.set("save003", map[int]bonuses{0: {500, 0, 0, 0, 0}}))
	try("later edit")
}

func TestLimits(t *testing.T) {
	w := newWorld(t)
	before := w.file("save003")
	for name, b := range map[string]map[int]bonuses{
		"negative":   {0: {-1, 0, 0, 0, 0}},
		"too high":   {0: {320, 10000, 0, 0, 0}},
		"HP":         {0: {100000, 0, 0, 0, 0}},
		"SPD":        {0: {320, 0, 0, 0, 0, 1000}},
		"nobody":     {9: {1, 0, 0, 0, 0}},
		"one of two": {1: {5, 5, 5, 5, 5}, 2: {0, 0, 0, 0, 99999}},
	} {
		if err := w.set("save003", b); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
	if !bytes.Equal(w.file("save003"), before) {
		t.Error("the save changed")
	}
	must(t, w.set("save003", map[int]bonuses{0: {99999, 9999, 9999, 9999, 9999, 999, 999, 999, 999, 999}}))
	p, _ := unpack(w.file("save003"))
	for i, s := range stats {
		if i != 2 && i != 9 && int(le.Uint32(records(p)[0][s.total:])) != s.maxTotal { // DEF has 20% taken off, AEV has no cap
			t.Errorf("%s total %d", s.name, le.Uint32(records(p)[0][s.total:]))
		}
	}
	// Taking HP away also lowers current HP, as in the game.
	must(t, w.set("save003", map[int]bonuses{0: {0, 0, 0, 0, 0}}))
	p, _ = unpack(w.file("save003"))
	if r := records(p)[0]; le.Uint32(r[maxHP:]) != 161 || le.Uint32(r[curHP:]) != 161 {
		t.Errorf("HP %d of %d", le.Uint32(r[curHP:]), le.Uint32(r[maxHP:]))
	}
}

func TestRefusesOddFiles(t *testing.T) {
	w := newWorld(t)
	good := fakePayload(t, w.g)
	raw := func(slot string, b []byte) {
		w.put(slot, good, "2026-12-24T10:00")
		must(t, os.WriteFile(filepath.Join(w.saves, slot, "user.dat"), b, 0o644))
	}
	packed, err := pack(good)
	must(t, err)
	raw("save010", nil)
	raw("save011", []byte("not a save"))
	raw("save012", packed[:len(packed)/2])
	flipped := bytes.Clone(packed)
	flipped[len(flipped)/2] ^= 0xFF
	raw("save013", flipped)
	for _, slot := range []string{"save010", "save011", "save012", "save013", "../save003", "save999", ""} {
		if _, err := w.open(w.g, w.saves, slot); err == nil {
			t.Errorf("%q was opened", slot)
		}
	}
	// A valid file whose stats the game can't explain.
	odd := bytes.Clone(good)
	for _, r := range records(odd) {
		le.PutUint32(r[stats[1].total:], 4)
	}
	le.PutUint32(odd[8:], checksum(odd))
	w.put("save014", odd, "2026-12-24T10:00")
	if _, err := w.open(w.g, w.saves, "save014"); !errors.Is(err, errNoFit) {
		t.Errorf("got %v", err)
	}
	if err := w.edit(w.g, w.saves, "save014", hashOf(w.file("save014")), map[int]bonuses{0: {1, 1, 1, 1, 1}}, nil, nil); !errors.Is(err, errNoFit) {
		t.Errorf("got %v", err)
	}
	// One odd save doesn't hide the others.
	list, err := w.listSaves(w.saves)
	must(t, err)
	if len(list) != 6 || list[0].Slot != "save003" {
		t.Errorf("%+v", list)
	}
}

func TestUnpackedSave(t *testing.T) {
	w := newWorld(t)
	p := fakePayload(t, w.g)
	w.put("save020", p, "2026-12-24T10:00")
	must(t, os.WriteFile(filepath.Join(w.saves, "save020", "user.dat"), p, 0o644))
	must(t, w.set("save020", map[int]bonuses{0: {500, 0, 0, 0, 0}}))
	if b := w.file("save020"); !bytes.HasPrefix(b, frameStart) || w.look("save020").Members[0].Bonus[0] != 500 {
		t.Error("an unpacked save was not edited properly")
	}
	must(t, w.restore(w.saves, "save020", w.look("save020").Hash))
	if !bytes.Equal(w.file("save020"), p) {
		t.Error("not restored exactly")
	}
}

func TestList(t *testing.T) {
	w := newWorld(t)
	w.put("save001", fakePayload(t, w.g), "2026-12-24T22:08")
	must(t, os.MkdirAll(filepath.Join(w.saves, "sdmem000"), 0o755))
	must(t, os.MkdirAll(filepath.Join(w.saves, "save050"), 0o755)) // empty slot
	list, err := w.listSaves(w.saves)
	must(t, err)
	if len(list) != 2 || list[0].Slot != "save001" {
		t.Fatalf("%+v", list)
	}
	s := list[1]
	if s.Title != "Chapter 2 - Madrigal of the White Flower" || s.Difficulty != "Nightmare" || s.Place != "Jenis Royal Academy" || s.Playtime != "28:59" || s.Time != "2026-12-24T20:01:09" {
		t.Errorf("%+v", s)
	}
}

func TestServer(t *testing.T) {
	w := newWorld(t)
	t.Setenv("SKYSTAT_GAME", fakeGame(t))
	t.Setenv("SKYSTAT_SAVES", w.saves)
	w.token, w.host = "secret", "127.0.0.1:1"
	call := func(method, path, token, host, body string) (int, map[string]any) {
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Host = host
		r.Header.Set("X-Token", token)
		rec := httptest.NewRecorder()
		w.routes().ServeHTTP(rec, r)
		var j map[string]any
		json.Unmarshal(rec.Body.Bytes(), &j)
		return rec.Code, j
	}
	for _, c := range [][2]string{{"wrong", w.host}, {"secret", "evil.example"}} {
		for _, p := range []string{"/api/state", "/shot?slot=save003&t=" + c[0]} {
			if code, _ := call("GET", p, c[0], c[1], ""); code != http.StatusForbidden {
				t.Errorf("%s with %v: %d", p, c, code)
			}
		}
	}
	if code, _ := call("GET", "/shot?t=secret&slot=../../x", "", w.host, ""); code != http.StatusForbidden {
		t.Errorf("odd slot name: %d", code)
	}
	code, j := call("GET", "/api/state", w.token, w.host, "")
	open, _ := j["open"].(map[string]any)
	if code != 200 || open["slot"] != "save003" || len(open["members"].([]any)) != partySize {
		t.Fatalf("%d %v", code, j)
	}
	hash := open["hash"].(string)
	for _, body := range []string{`{`, `{"hash":"` + hash + `","bonus":{"0":[1,2]}}`, `{"hash":"` + hash + `","bonus":{"0":[1,2,3,4,5]}}`, `{"hash":"` + hash + `","bonus":{"0":[1,2,3,4,5,6,7,8,9,1.5]}}`, `{"hash":"","bonus":{"0":[1,2,3,4,5,6,7,8,9,10]}}`} {
		if code, j := call("POST", "/api/save?slot=save003", w.token, w.host, body); code != 400 || j["error"] == "" {
			t.Errorf("%s: %d %v", body, code, j)
		}
	}
	code, j = call("POST", "/api/save?slot=save003", w.token, w.host, `{"hash":"`+hash+`","bonus":{"0":[1,2,3,4,5,6,7,8,9,10]},"levelUp":true}`)
	open = j["open"].(map[string]any)
	if code != 200 || open["edited"] != true || open["levelUp"] != true {
		t.Fatalf("%d %v", code, j)
	}
	code, j = call("POST", "/api/restore?slot=save003", w.token, w.host, `{"hash":"`+open["hash"].(string)+`"}`)
	if code != 200 || j["open"].(map[string]any)["hash"] != hash {
		t.Errorf("%d %v", code, j)
	}
	if code, _ := call("POST", "/api/path", w.token, w.host, `{"saves":"/nowhere"}`); code != 400 {
		t.Error("accepted a folder without saves")
	}
}

// TestRealFiles goes through real saves when SKYSTAT_GAME and SKYSTAT_SAVES point at copies of them.
// It only ever writes to temporary folders.
func TestRealFiles(t *testing.T) {
	game, saves := pacDirOf(os.Getenv("SKYSTAT_GAME")), savesDirOf(os.Getenv("SKYSTAT_SAVES"))
	if game == "" || saves == "" {
		t.Skip("no real files given")
	}
	g, err := loadGame(game)
	must(t, err)
	w := &world{app: &app{dir: t.TempDir()}, t: t, g: g, saves: filepath.Join(t.TempDir(), "savedata")}
	es, _ := os.ReadDir(saves)
	kinds := map[string]int{}
	for _, x := range g.bag {
		if kinds[x.Page]++; (x.Page == "accessories" || x.Page == "armor") != (x.Effect != "") || strings.Contains(x.Effect, "%d") {
			t.Errorf("%+v", x)
		}
	}
	if kinds["quartz"] != 84 || kinds["armor"] != 55 || kinds["accessories"] != 54 || kinds["ingredients"] != 45 {
		t.Errorf("%v", kinds)
	}
	n, checked, passing, repeated := 0, 0, 0, 0
	var last map[int][]byte // the party in the save before
	var lastPayload []byte
	for _, e := range es {
		b, err := os.ReadFile(filepath.Join(saves, e.Name(), "user.dat"))
		if err != nil || !slotName.MatchString(e.Name()) {
			continue
		}
		p, err := unpack(b)
		if err != nil {
			t.Errorf("%s: %v", e.Name(), err)
			continue
		}
		recs := records(p)
		if len(recs) != partySize {
			t.Errorf("%s has %d party members", e.Name(), len(recs))
		}
		for c, r := range recs {
			b, ps := readBonus(r), g.partsOf(r, c)
			for i, s := range stats {
				checked++
				switch d := int(le.Uint32(r[s.total:])) - ps[i].total(b[i]); {
				case d == 100000 && s.name == "ACC":
					passing++
				case d != 0:
					t.Errorf("%s, member %d, %s: %d in the save, %d worked out", e.Name(), c, s.name, le.Uint32(r[s.total:]), ps[i].total(b[i]))
				}
			}
			// Where only permanent bonuses changed since the save before, making the same change
			// here has to give exactly what the game wrote.
			x := last[c]
			if x == nil || bytes.Equal(x, r) {
				continue
			}
			same, step := bytes.Clone(r), bytes.Clone(lastPayload)
			z, changed := records(step)[c], readBonus(x) != b
			for i, s := range stats {
				copy(same[s.bonus:s.bonus+4], x[s.bonus:])
				copy(same[s.total:s.total+4], x[s.total:])
				if i < 5 { // cooking's share of the first five, which the app itself never changes
					changed = changed || !bytes.Equal(r[s.other:s.other+4], x[s.other:s.other+4])
					copy(same[s.other:s.other+4], x[s.other:])
					copy(z[s.other:s.other+4], r[s.other:])
				}
			}
			if !changed || !bytes.Equal(same, x) {
				continue
			}
			for i, was := range g.partsOf(z, c) {
				if i < 5 {
					le.PutUint32(z[stats[i].total:], uint32(was.total(readBonus(z)[i])))
				}
			}
			q, err := g.build(step, map[int]bonuses{c: b}, nil, nil)
			must(t, err)
			if repeated++; !bytes.Equal(records(q)[c], r) {
				t.Errorf("%s, member %d: not what the game made of the same change", e.Name(), c)
			}
		}
		last, lastPayload = recs, p
		must(t, os.MkdirAll(filepath.Join(w.saves, e.Name()), 0o755))
		must(t, os.WriteFile(filepath.Join(w.saves, e.Name(), "user.dat"), b, 0o644))
		must(t, w.set(e.Name(), map[int]bonuses{0: {1234, 56, 78, 90, 12, 34, 56, 78, 90, 12}, 3: {0, 9999, 0, 1, 0, 999, 0, 100, 0, 100}}))
		q, err := unpack(w.file(e.Name()))
		must(t, err)
		diff := 0
		for i := range p {
			if p[i] != q[i] {
				diff++
			}
		}
		if diff > 4+2*len(stats)*8 || !g.fits(q) {
			t.Errorf("%s: %d bytes changed", e.Name(), diff)
		}
		// Everything at once, on top of the originals: only those amounts, their marks and the checksum change.
		up := n%2 == 0
		bag, mine := map[int]int{}, map[int]bool{0x32: true, 8: true, 9: true, 10: true, 11: true}
		for i, x := range g.bag {
			bag[x.ID] = (i*7 + n) % (x.Max + 1)
			for k := 0; k < 3; k++ { // the amount and the mark
				mine[bagAt+4*x.ID+k] = true
			}
		}
		must(t, w.edit(g, w.saves, e.Name(), w.look(e.Name()).Hash, nil, bag, &up))
		q, err = unpack(w.file(e.Name()))
		must(t, err)
		for i := range p {
			if p[i] != q[i] && !mine[i] {
				t.Fatalf("%s: byte %#x changed", e.Name(), i)
			}
		}
		if o := w.look(e.Name()); o.LevelUp != up || (p[0x32]^q[0x32])&^0x10 != 0 {
			t.Errorf("%s: enemy levels, byte %#x to %#x", e.Name(), p[0x32], q[0x32])
		}
		for _, s := range w.look(e.Name()).Bag {
			if s.Bag != bag[s.ID] || s.Orig != inBag(p, s.ID) {
				t.Errorf("%s: %+v", e.Name(), s)
			}
		}
		must(t, w.restore(w.saves, e.Name(), w.look(e.Name()).Hash))
		if !bytes.Equal(w.file(e.Name()), b) {
			t.Errorf("%s: not restored exactly", e.Name())
		}
		n++
	}
	t.Logf("%d saves, %d totals (%d with a passing effect), %d changes by the game repeated, %s", n, checked, passing, repeated, g.version)
}
