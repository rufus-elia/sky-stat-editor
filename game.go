package main

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path"
	"path/filepath"
	"strings"
)

var le = binary.LittleEndian

// stat is one of the stats the game keeps a permanent bonus for.
type stat struct {
	name     string
	bonus    int    // the bonus this app changes, in a character record
	other    int    // a second bonus the game adds, in a character record. The app only counts it
	total    int    // the result, in a character record
	base     int    // value at level 0, in a StatusParam row
	growth   int    // gain per level, in a StatusParam row, if there is any
	flat     int    // flat amount, in an item row
	plus     uint16 // item effect that adds a percentage, if there is one
	minus    uint16 // item effect that takes a percentage away, if there is one
	max      int    // the game's limit for the bonus
	maxTotal int    // and for the total
}

// Droplets and elixirs raise the first five. Cooking a dish for the first time raises any of
// them, but keeps its share of the first five in a bonus of its own.
var stats = [10]stat{
	{"HP", 0x9C, 0xEC, 0x10, 0xE4, 0xE8, 0x80, 1001, 0, 99999, 99999},
	{"STR", 0xA0, 0xF0, 0x24, 0xF8, 0xFC, 0x88, 1004, 0, 9999, 9999},
	{"DEF", 0xA4, 0xF4, 0x28, 0x100, 0x104, 0x8C, 1005, 1010, 9999, 9999},
	{"ATS", 0xA8, 0xF8, 0x2C, 0x108, 0x10C, 0x90, 1006, 0, 9999, 9999},
	{"ADF", 0xAC, 0xFC, 0x30, 0x110, 0x114, 0x94, 1007, 1011, 9999, 9999},
	{"SPD", 0x108, 0xB8, 0x34, 0x118, 0x11C, 0xB0, 1008, 0, 999, 999},
	{"ACC", 0x10C, 0xBC, 0x60, 0x140, 0, 0xA0, 0, 0, 999, 999},
	{"CRT", 0x110, 0xC0, 0x6C, 0x148, 0, 0xAC, 0, 0, 999, 999},
	{"EVA", 0x114, 0xC4, 0x64, 0x144, 0, 0xA4, 0, 0, 999, 999},
	{"AEV", 0x118, 0xC8, 0x68, 0x13C, 0, 0xA8, 0, 0, 999, math.MaxInt32}, // the game doesn't cap this total
}

// bonuses are a character's permanent bonuses, in the order of stats.
type bonuses [len(stats)]int

const partySize = 8

// gameData holds the game's own numbers that go into a character's totals.
type gameData struct {
	version string
	status  [partySize][]byte   // each party member's StatusParam row
	slots   [partySize][][]byte // and their OrbmentSlotParam rows, in order
	items   map[uint32][]byte
	bag     []item // what can be changed in the bag, in the order of the item table
}

// item is something in the bag that this app can change the amount of.
type item struct {
	ID     int    `json:"id"`
	Name   string `json:"name"`
	Page   string `json:"page"`             // quartz, armor, accessories or ingredients
	Group  string `json:"group"`            // the row on that page it is under
	Max    int    `json:"max"`              // the most the bag holds
	Effect string `json:"effect,omitempty"` // what wearing it does
}

// Numbers in ItemTableData: the kind of an item, and the section of the game's menu it is in.
const (
	armorKind, bootsKind, accessoryKind, quartzKind, materialKind = 12, 13, 14, 18, 20
	ingredientTab, fishTab                                        = 7, 28
)

var elements = [...]string{"", "Earth", "Water", "Fire", "Wind", "Time", "Space", "Mirage"}

// placeOf returns the page and the row an item belongs on, or nothing if the app leaves it alone.
func placeOf(r []byte, name string) (page, group string) {
	switch id := le.Uint32(r); r[0x18] {
	case quartzKind:
		if e := int(le.Uint16(r[0x1E:])); e >= 1 && e < len(elements) {
			return "quartz", elements[e]
		}
	case armorKind:
		return "armor", "Armor"
	case bootsKind:
		return "armor", "Boots"
	case accessoryKind:
		switch {
		case id >= 1600 && id < 1700:
			return "accessories", "Against ailments"
		case id >= 1700 && id < 1800:
			return "accessories", "Spheres"
		}
		return "accessories", "Others"
	case materialKind: // also what strengthens weapons, which is in a different tab
		switch tab := r[0x19]; {
		case tab == fishTab:
			return "ingredients", "Fish"
		case tab == ingredientTab && strings.HasPrefix(name, "Monster "):
			return "ingredients", "From monsters"
		case tab == ingredientTab:
			return "ingredients", "Groceries"
		}
	}
	return "", ""
}

// flats are the flat amounts in an item row, in the order the game lists them.
var flats = []struct {
	name string
	at   int
}{{"HP", 0x80}, {"EP", 0x84}, {"STR", 0x88}, {"DEF", 0x8C}, {"ATS", 0x90}, {"ADF", 0x94}, {"ACC", 0xA0}, {"EVA", 0xA4}, {"AEV", 0xA8}, {"CRT", 0xAC}, {"SPD", 0xB0}, {"MOV", 0xB4}}

// partyNames are the party members by ID, for things only one of them can wear.
var partyNames = [partySize]string{"Estelle", "Joshua", "Schera", "Olivier", "Kloe", "Agate", "Tita", "Zin"}

// effectOf says what wearing an item does, and who can if it isn't everyone. help holds the game's own words for each effect ID,
// such as "Resist Poison (%d%%)".
func effectOf(r []byte, help map[uint16]string) string {
	var out []string
	for e := 0; e < 5; e++ {
		h := help[le.Uint16(r[0x2C+16*e:])]
		if h == "" {
			continue
		}
		for k := 0; k < 3; k++ {
			h = strings.Replace(h, "%d", fmt.Sprint(int32(le.Uint32(r[0x30+16*e+4*k:]))), 1)
		}
		out = append(out, strings.ReplaceAll(h, "%%", "%"))
	}
	for _, f := range flats {
		if v := int32(le.Uint32(r[f.at:])); v != 0 {
			out = append(out, fmt.Sprintf("%s%+d", f.name, v))
		}
	}
	s := strings.Join(out, ", ")
	if who := le.Uint16(r[4:]); who < partySize {
		s = strings.TrimPrefix(s+". Only for "+partyNames[who], ". ")
	}
	return s
}

var errTables = errors.New("the game's files are not in a format this app knows")

// readTables returns tables from a .pac archive by file name.
func readTables(pac string, names ...string) (map[string][]byte, error) {
	f, err := os.Open(pac)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	head := make([]byte, 16)
	if _, err := io.ReadFull(f, head); err != nil || string(head[:4]) != "FPAC" {
		return nil, errTables
	}
	n := int(le.Uint32(head[4:]))
	if n > 10000 {
		return nil, errTables
	}
	dir := make([]byte, 32*n)
	if _, err := io.ReadFull(f, dir); err != nil {
		return nil, errTables
	}
	want := map[string]bool{}
	for _, name := range names {
		want[name] = true
	}
	out := map[string][]byte{}
	for ; len(dir) > 0; dir = dir[32:] {
		nameAt, size, at := le.Uint64(dir[8:]), le.Uint64(dir[16:]), le.Uint64(dir[24:])
		b := make([]byte, 128)
		k, _ := f.ReadAt(b, int64(nameAt))
		name := path.Base(cstr(b[:k], 0))
		if !want[name] {
			continue
		}
		if size > 64<<20 {
			return nil, errTables
		}
		t := make([]byte, size)
		if _, err := f.ReadAt(t, int64(at)); err != nil {
			return nil, errTables
		}
		out[name] = t
	}
	for _, name := range names {
		if out[name] == nil {
			return nil, errTables
		}
	}
	return out, nil
}

// cstr reads the zero-terminated text at o.
func cstr(b []byte, o uint64) string {
	if o >= uint64(len(b)) {
		return ""
	}
	e := bytes.IndexByte(b[o:], 0)
	if e < 0 {
		return ""
	}
	return string(b[o : o+uint64(e)])
}

// rows returns the rows of a named block, which must be at least min bytes long each.
func rows(t []byte, name string, min int) ([][]byte, error) {
	if len(t) < 8 || string(t[:4]) != "#TBL" {
		return nil, errTables
	}
	n := int(le.Uint32(t[4:]))
	for i := 0; i < n && 8+(i+1)*80 <= len(t); i++ {
		h := t[8+i*80:]
		if cstr(h[:64], 0) != name {
			continue
		}
		at, size, count := int(le.Uint32(h[68:])), int(le.Uint32(h[72:])), int(le.Uint32(h[76:]))
		if size < min || at+size*count > len(t) {
			return nil, errTables
		}
		out := make([][]byte, count)
		for k := range out {
			out[k] = t[at+k*size : at+(k+1)*size]
		}
		return out, nil
	}
	return nil, errTables
}

// effectHelp returns the game's words for item effects. Without them the app works as well.
func effectHelp(pac string) map[uint16]string {
	const name = "t_itemhelp.tbl"
	out := map[uint16]string{}
	t, err := readTables(pac, name)
	if err != nil {
		return out
	}
	help, _ := rows(t[name], "SkillEffectHelpData", 16)
	for _, r := range help {
		out[le.Uint16(r)] = cstr(t[name], le.Uint64(r[8:]))
	}
	return out
}

func loadGame(pacDir string) (*gameData, error) {
	const names, status, itemTable, orbment, text = "t_name.tbl", "t_status.tbl", "t_item.tbl", "t_orbment.tbl", "t_text.tbl"
	pac := filepath.Join(pacDir, "table_en.pac")
	t, err := readTables(pac, names, status, itemTable, orbment, text)
	if err != nil {
		return nil, err
	}
	g := &gameData{items: map[uint32][]byte{}}

	// A character's name entry says which status row is theirs.
	people, err := rows(t[names], "NameTableData", 0x48)
	if err != nil {
		return nil, err
	}
	params, err := rows(t[status], "StatusParam", 0x14C)
	if err != nil {
		return nil, err
	}
	byKey := map[string][]byte{}
	for _, r := range params {
		if k := cstr(t[status], le.Uint64(r)); byKey[k] == nil {
			byKey[k] = r
		}
	}
	for _, r := range people {
		if c := le.Uint16(r); c < partySize && g.status[c] == nil {
			g.status[c] = byKey[cstr(t[names], le.Uint64(r[0x40:]))]
		}
	}
	for _, r := range g.status {
		if r == nil {
			return nil, errTables
		}
	}

	items, err := rows(t[itemTable], "ItemTableData", 0xD0)
	if err != nil {
		return nil, err
	}
	help := effectHelp(pac)
	for _, r := range items {
		g.items[le.Uint32(r)] = r
		x := item{ID: int(le.Uint32(r)), Name: strings.TrimSpace(cstr(t[itemTable], le.Uint64(r[0xC8:]))), Max: int(le.Uint32(r[0xB8:]))}
		x.Page, x.Group = placeOf(r, x.Name)
		if x.Page == "" || x.ID >= bagSize || x.Name == "" || x.Max < 1 || x.Max > 9999 {
			continue
		}
		if x.Page == "accessories" || x.Page == "armor" {
			x.Effect = effectOf(r, help)
		}
		g.bag = append(g.bag, x)
	}
	slots, err := rows(t[orbment], "OrbmentSlotParam", 12)
	if err != nil {
		return nil, err
	}
	for _, r := range slots {
		if c := le.Uint32(r); c < partySize {
			g.slots[c] = append(g.slots[c], r)
		}
	}

	if texts, err := rows(t[text], "TextTableData", 16); err == nil {
		for _, r := range texts {
			if cstr(t[text], le.Uint64(r)) == "TXT_TITLE_PATCH_VER" {
				g.version = cstr(t[text], le.Uint64(r[8:]))
			}
		}
	}
	return g, nil
}

// parts is what a total is made of besides the bonus the app changes.
type parts struct {
	Rest     int `json:"rest"`     // level, the other bonus, orbment slots, gear and quartz
	Percent  int `json:"percent"`  // added on top of everything
	Max      int `json:"max"`      // the highest bonus
	MaxTotal int `json:"maxTotal"` // and the highest total
}

// partsOf works out a party member's stats the way the game does (sora_1st.exe 1.06.3,
// functions at 0xdfde0, 0xe0110 and 0xe02c0).
func (g *gameData) partsOf(rec []byte, member int) (out [len(stats)]parts) {
	level := float32(le.Uint32(rec[4:]))
	var gear []uint32
	for i := 0; i < 10; i++ { // equipment
		gear = append(gear, le.Uint32(rec[0x25C+4*i:]))
	}
	for i := 0; i < 6; i++ { // quartz
		gear = append(gear, le.Uint32(rec[0x22C+4*i:]))
	}
	for i, s := range stats {
		row := g.status[member]
		p := parts{Max: s.max, MaxTotal: s.maxTotal}
		p.Rest = int(int32(le.Uint32(row[s.base:]))) + int(int32(le.Uint32(rec[s.other:])))
		if s.growth != 0 {
			p.Rest += int(float32(level * math.Float32frombits(le.Uint32(row[s.growth:]))))
		}
		if s.name == "ATS" { // every opened orbment slot adds some
			for k, slot := range g.slots[member] {
				if k < 6 && le.Uint32(rec[0x244+4*k:]) > 0 {
					p.Rest += int(le.Uint16(slot[10:]))
				}
			}
		}
		for _, id := range gear {
			it := g.items[id]
			if id == 0 || it == nil {
				continue
			}
			p.Rest += int(int32(le.Uint32(it[s.flat:])))
			for e := 0; e < 5; e++ {
				kind, v := le.Uint16(it[0x2C+16*e:]), int(int32(le.Uint32(it[0x30+16*e:])))
				if kind != 0 && kind == s.plus {
					p.Percent += v
				}
				if kind != 0 && kind == s.minus {
					p.Percent -= v
				}
			}
		}
		out[i] = p
	}
	return out
}

func (p parts) total(bonus int) int {
	t := p.Rest + bonus
	t += t * p.Percent / 100
	return min(max(t, 0), p.MaxTotal)
}

func inRange(s stat, v int) error {
	if v < 0 || v > s.max {
		return fmt.Errorf("the %s bonus must be from 0 to %d", s.name, s.max)
	}
	return nil
}
