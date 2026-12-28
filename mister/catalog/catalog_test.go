// Zaparoo Core
// Copyright (c) 2026 The Zaparoo Project Contributors.
// SPDX-License-Identifier: GPL-3.0-or-later
//
// This file is part of Zaparoo Core.
//
// Zaparoo Core is free software: you can redistribute it and/or modify
// it under the terms of the GNU General Public License as published by
// the Free Software Foundation, either version 3 of the License, or
// (at your option) any later version.
//
// Zaparoo Core is distributed in the hope that it will be useful,
// but WITHOUT ANY WARRANTY; without even the implied warranty of
// MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE.  See the
// GNU General Public License for more details.
//
// You should have received a copy of the GNU General Public License
// along with Zaparoo Core.  If not, see <http://www.gnu.org/licenses/>.

package catalog_test

import (
	"errors"
	"slices"
	"sync"
	"testing"

	"github.com/ZaparooProject/zaparoo-core/mister/catalog"
)

func TestDVDPlayerDefinition(t *testing.T) {
	t.Parallel()

	core, err := catalog.Get("DVDPlayer")
	if err != nil {
		t.Fatal(err)
	}
	if core.RBF != "_Other/DVD" || core.SetName != "DVD" {
		t.Fatalf("unexpected DVD core: %+v", core)
	}
	params, err := catalog.PathToMGLDef(core, "Movie.ISO")
	if err != nil {
		t.Fatal(err)
	}
	if params.Method != "s" || params.Index != 0 || params.Delay != 2 {
		t.Fatalf("unexpected DVD mount parameters: %+v", params)
	}
	if _, err := catalog.PathToMGLDef(core, "Movie.mkv"); err == nil {
		t.Fatal("DVD core must not accept general video files")
	}
}

func TestCatalogDefinitions(t *testing.T) {
	t.Parallel()

	all := catalog.All()
	if len(all) != 182 {
		t.Fatalf("expected 182 systems, got %d", len(all))
	}
	if all[0].ID != "3DO" {
		t.Fatalf("catalog is not sorted: first ID %q", all[0].ID)
	}
	for _, core := range all {
		if len(core.Folders) == 0 || len(core.Extensions) == 0 {
			t.Fatalf("standalone scan metadata missing for %s", core.ID)
		}
	}

	nes, err := catalog.Get("NES")
	if err != nil {
		t.Fatal(err)
	}
	if len(nes.Folders) == 0 || nes.Folders[0] != "NES" {
		t.Fatalf("unexpected NES folders: %#v", nes.Folders)
	}
	if len(nes.Slots) == 0 || len(nes.Slots[0].Exts) == 0 {
		t.Fatalf("NES slots missing: %#v", nes.Slots)
	}
}

func TestCatalogReturnsDeepCopies(t *testing.T) {
	t.Parallel()

	first, err := catalog.Get("NES")
	if err != nil {
		t.Fatal(err)
	}
	first.Folders[0] = "changed"
	first.Slots[0].Exts[0] = ".changed"
	first.Slots[0].Mgl.Delay = 999

	second, err := catalog.Get("NES")
	if err != nil {
		t.Fatal(err)
	}
	if second.Folders[0] == "changed" || second.Slots[0].Exts[0] == ".changed" || second.Slots[0].Mgl.Delay == 999 {
		t.Fatal("catalog caller mutated canonical definition")
	}
}

func TestLookupAndGroups(t *testing.T) {
	t.Parallel()

	core, err := catalog.Lookup("neS")
	if err != nil {
		t.Fatal(err)
	}
	if core.ID != "NES" {
		t.Fatalf("unexpected lookup result: %#v", core)
	}

	group, err := catalog.GetGroup("NES")
	if err != nil {
		t.Fatal(err)
	}
	base, _ := catalog.Get("NES")
	music, _ := catalog.Get("NESMusic")
	fds, _ := catalog.Get("FDS")
	wantSlots := len(base.Slots) + len(music.Slots) + len(fds.Slots)
	if len(group.Slots) != wantSlots {
		t.Fatalf("group slots: want %d, got %d", wantSlots, len(group.Slots))
	}
}

func TestPathToMGLDef(t *testing.T) {
	t.Parallel()

	core, err := catalog.Get("Nintendo64")
	if err != nil {
		t.Fatal(err)
	}
	params, err := catalog.PathToMGLDef(core, "MARIO.V64")
	if err != nil {
		t.Fatal(err)
	}
	if params == nil || params.Method == "" {
		t.Fatalf("unexpected params: %#v", params)
	}
	if _, err = catalog.PathToMGLDef(core, "unknown.zip"); err == nil {
		t.Fatal("expected unmatched extension error")
	}
}

// The N64 core mounts 64DD disk images through its third file slot
// ("F3,NDDndd,Load 64DD Disk"); cartridges stay on the first.
func TestPathToMGLDefN64DDDisk(t *testing.T) {
	t.Parallel()

	core, err := catalog.Get("Nintendo64")
	if err != nil {
		t.Fatal(err)
	}
	disk, err := catalog.PathToMGLDef(core, "Game Name.NDD")
	if err != nil {
		t.Fatal(err)
	}
	if disk.Method != "f" || disk.Index != 3 {
		t.Fatalf("ndd params: want f/3, got %#v", disk)
	}
	cart, err := catalog.PathToMGLDef(core, "Game Name.z64")
	if err != nil {
		t.Fatal(err)
	}
	if cart.Method != "f" || cart.Index != 1 {
		t.Fatalf("z64 params: want f/1, got %#v", cart)
	}
}

// The ao486 core takes CD images on IDE 1-0 ("S4,VHDISOCUECHD,IDE 1-0") and
// hard disks on IDE 0-0.
func TestPathToMGLDefAo486(t *testing.T) {
	t.Parallel()

	core, err := catalog.Get("ao486")
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]int{"Game.chd": 4, "Game.iso": 4, "Game.cue": 4, "Game.vhd": 2} {
		def, err := catalog.PathToMGLDef(core, name)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if def.Method != "s" || def.Index != want {
			t.Fatalf("%s params: want s/%d, got %#v", name, want, def)
		}
	}
}

// The Apple-II core mounts WOZ images in its first floppy drive (S0).
func TestAppleIIWOZUsesFirstDrive(t *testing.T) {
	t.Parallel()

	core, err := catalog.Get("AppleII")
	if err != nil {
		t.Fatal(err)
	}
	params, err := catalog.PathToMGLDef(core, "Game.WOZ")
	if err != nil {
		t.Fatal(err)
	}
	if params == nil || params.Method != "s" || params.Index != 0 {
		t.Fatalf("unexpected params: %#v", params)
	}
}

// A slot with no mgl block is how the catalog says "this extension launches
// directly", and that has to stay distinguishable from an extension no slot
// claims: reporting Arcade's .mra as unmatched would fail every arcade launch.
func TestPathToMGLDefReportsSlotsWithoutParams(t *testing.T) {
	t.Parallel()

	core := &catalog.Core{
		ID: "Test",
		Slots: []catalog.Slot{
			{Exts: []string{".bin"}},
			{Exts: []string{".rom"}, Mgl: &catalog.MGLParams{Delay: 1, Method: "f", Index: 0}},
		},
	}

	direct, err := catalog.PathToMGLDef(core, "game.bin")
	if !errors.Is(err, catalog.ErrLaunchesDirectly) {
		t.Fatalf("a matched slot without params must say so: %v", err)
	}
	if direct != nil {
		t.Fatalf("expected no params alongside the sentinel, got %#v", direct)
	}

	_, err = catalog.PathToMGLDef(core, "game.iso")
	if err == nil || errors.Is(err, catalog.ErrLaunchesDirectly) {
		t.Fatalf("an unclaimed extension is not a direct launch: %v", err)
	}

	params, err := catalog.PathToMGLDef(core, "game.rom")
	if err != nil {
		t.Fatal(err)
	}
	if params == nil || params.Method != "f" {
		t.Fatalf("unexpected params: %#v", params)
	}
}

// The catalog ships this shape, so pin it against the real Arcade entry too.
func TestPathToMGLDefArcadeMRANeedsNoMGL(t *testing.T) {
	t.Parallel()

	core, err := catalog.Get("Arcade")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := catalog.PathToMGLDef(core, "maze_game.mra"); !errors.Is(err, catalog.ErrLaunchesDirectly) {
		t.Fatalf("arcade .mra launches directly: %v", err)
	}
}

func TestAtari800Definition(t *testing.T) {
	t.Parallel()

	// Atari800 core CONF_STR: S6=Boot D1, F8=Load Cart, S0-S3=Mount D1-D4 (no reboot)
	core, err := catalog.Get("Atari800")
	if err != nil {
		t.Fatal(err)
	}

	// Disk boot: method="s" index=6 matches core's "S6 Boot D1" token
	params, err := catalog.PathToMGLDef(core, "Bandits.atr")
	if err != nil {
		t.Fatalf("PathToMGLDef(%s, \"Bandits.atr\") failed: %v", core.ID, err)
	}
	if params.Method != "s" || params.Index != 6 {
		t.Fatalf("expected Disk D1 boot: method=\"s\" index=6, got %+v", params)
	}

	// Cartridge load: method="f" index=8 matches core's "F8 Load Cart" token
	params, err = catalog.PathToMGLDef(core, "atariblast.car")
	if err != nil {
		t.Fatalf("PathToMGLDef(%s, \"atariblast.car\") failed: %v", core.ID, err)
	}
	if params.Method != "f" || params.Index != 8 {
		t.Fatalf("expected Cartridge load: method=\"f\" index=8, got %+v", params)
	}
}

func TestGroupsIsSafeForConcurrentUse(t *testing.T) {
	t.Parallel()

	// Groups enriches member folders and extensions; readers must not observe
	// writes into the canonical catalog while doing so.
	var readers [8]struct{}
	var passes [20]struct{}

	var wg sync.WaitGroup
	wg.Add(len(readers))
	for range readers {
		go func() {
			defer wg.Done()
			for range passes {
				for _, members := range catalog.Groups() {
					for i := range members {
						_ = members[i].Folders
					}
				}
			}
		}()
	}
	wg.Wait()
}

// Each row pins a slot to the index its core declares in CONF_STR: an F or S
// entry's digit, which Main_MiSTer matches against the MGL index attribute.
func TestAddedCoreSlots(t *testing.T) {
	t.Parallel()

	tests := []struct {
		core   string
		file   string
		method string
		index  int
	}{
		{"C128", "game.d71", "s", 0},
		{"C128", "game.crt", "f", 2},
		{"CBMII", "game.d80", "s", 0},
		{"CBMII", "game.prg", "f", 9},
		{"Enterprise", "disk.img", "s", 1},
		{"Enterprise", "cart.rom", "f", 0},
		{"JR100", "game.prg", "f", 1},
		{"JR100", "game.bas", "f", 2},
		{"JR100", "tape.cmt", "s", 1},
		{"FM7", "tape.t77", "f", 1},
		{"FM7", "disk.d77", "s", 0},
		{"PC88", "disk.d88", "s", 0},
		{"Thomson", "cart.rom", "f", 1},
		{"Thomson", "tape.wav", "f", 2},
		{"Thomson", "disk.fd", "f", 3},
		{"StudioII", "game.st2", "f", 1},
		{"StudioII", "game.ch8", "f", 3},
		{"PocketStation", "card.gme", "f", 1},
		{"ColecoAdam", "disk.dsk", "s", 0},
		{"ColecoAdam", "tape.ddp", "s", 4},
		{"FMTowns", "disc.cue", "s", 0},
		{"FMTowns", "floppy.d88", "s", 1},
		{"FMTowns", "card.icm", "s", 2},
		{"FMTowns", "disk.vhd", "s", 4},
		{"PCFX", "disc.chd", "s", 0},
		{"PCFX", "disc.iso", "s", 0},
		{"MacLC", "floppy.dsk", "s", 6},
		{"MacLC", "disk.hda", "s", 0},
		{"MacLC", "disc.toast", "s", 4},
		{"MacQuadra800", "disk.vhd", "s", 0},
		{"PCjr", "cart.jrc", "f", 2},
		{"SGIIndy", "disk.img", "s", 1},
		{"SGIIndy", "disc.iso", "s", 3},
		{"NeXT", "disk.vhd", "s", 0},
		{"NeXT", "disc.cue", "s", 3},
		{"AtariLynx2P", "game.lyx", "f", 1},
		{"CoCo3", "game.ccc", "f", 1},
		{"CoCo3", "tape.cas", "f", 2},
		{"CoCo3", "disk.dsk", "s", 2},
		{"MacIIvi", "floppy.dsk", "f", 1},
		{"MacIIvi", "disc.chd", "s", 4},
		{"MacLCII", "disk.hda", "s", 0},
		{"SparcStation", "disc.iso", "s", 2},
		{"ND120", "tape.bpu", "s", 4},
		{"TI89", "os.89u", "f", 0},
		{"Solarus", "quest.sol", "s", 0},
		{"BennuGD", "game.dcb", "s", 0},
		{"SBC7", "program.h7x", "f", 0},
		{"NDS", "game.nds", "f", 3},
		{"CommanderX16", "card.img", "s", 0},
		{"CommanderX16", "cart.crt", "s", 2},
		{"PC98", "disk.d88", "s", 0},
		{"PC98", "disc.iso", "s", 4},
		{"Atari2600ARM", "game.a26", "f", 1},
		{"System80", "disk.dmk", "s", 0},
		{"System80", "tape.cas", "f", 1},
		{"Z486", "disc.chd", "s", 4},
		{"PC110", "disk.vhd", "s", 2},
		{"Raster", "film.mpg", "s", 0},
		{"Phosphor", "song.flac", "s", 0},
		{"ZX81", "game.p", "f", 0},
		{"ZX81", "game.o", "f", 0},
		{"Aquarius", "tape.caq", "f", 0},
		{"TRS80", "disk.dsk", "s", 1},
		{"TRS80", "disk.jv1", "s", 1},
		{"Vector06C", "game.rom", "f", 0},
		{"BK0011M", "game.bin", "f", 0},
		{"Oric", "tape.tap", "f", 1},
		{"Oric", "snap.sna", "f", 4},
		{"PC88", "tape.cmt", "s", 4},
		{"AcornElectron", "tape.uef", "f", 2},
		{"ZXSpectrum", "tape.pzx", "f", 2},
	}

	for i := range tests {
		tt := tests[i]
		t.Run(tt.core+"/"+tt.file, func(t *testing.T) {
			t.Parallel()

			core, err := catalog.Get(tt.core)
			if err != nil {
				t.Fatal(err)
			}
			params, err := catalog.PathToMGLDef(core, tt.file)
			if err != nil {
				t.Fatal(err)
			}
			if params.Method != tt.method || params.Index != tt.index {
				t.Fatalf("want %s/%d, got %s/%d", tt.method, tt.index, params.Method, params.Index)
			}
		})
	}
}

func TestAquariusCartridgeHasNoSlot(t *testing.T) {
	t.Parallel()

	core, err := catalog.Get("Aquarius")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := catalog.PathToMGLDef(core, "cart.bin"); err == nil {
		t.Fatal("both Aquarius file entries are unnumbered, so MGL can only reach the tape")
	}
}

// TestMGLSlotsMatchCoreMenu pins MGL slots to the F/S entry each core declares
// in its CONF_STR. Since Main_MiSTer 20261203 an MGL whose type and index
// match no menu entry is dropped instead of loaded, so an off-by-one index
// leaves the core at its menu. An unnumbered entry such as "F,NES" is index 0.
func TestMGLSlotsMatchCoreMenu(t *testing.T) {
	t.Parallel()

	tests := []struct {
		core   string
		file   string
		method string
		index  int
	}{
		{"NES", "game.nes", "f", 0},          // F,NES
		{"NESMusic", "song.nsf", "f", 0},     // F,NES
		{"FDS", "disk.fds", "f", 0},          // F,NES
		{"SNES", "game.sfc", "f", 1},         // FS1,SFCSMCBINBS
		{"SNESMusic", "song.spc", "f", 4},    // FS4,SPC
		{"GBA", "game.gba", "f", 0},          // FS,GBA
		{"GBA2P", "game.gba", "f", 0},        // FS,GBA
		{"Sega32X", "game.32x", "f", 0},      // FS,32X
		{"AtariLynx", "game.lnx", "f", 0},    // FS,LNXLYX
		{"ChannelF", "game.bin", "f", 0},     // FS,ROMBIN
		{"Apogee", "game.rka", "f", 0},       // F,RKARKRGAM
		{"Arcadia", "game.bin", "f", 0},      // F,BIN
		{"Astrocade", "game.bin", "f", 0},    // F,BIN
		{"ColecoAdam", "game.col", "f", 0},   // F,COLBINROM
		{"Galaksija", "tape.tap", "f", 0},    // F,TAP
		{"GameNWatch", "game.bin", "f", 0},   // F,BIN
		{"Interact", "tape.cin", "f", 0},     // F,CINK7
		{"Jupiter", "tape.ace", "f", 0},      // F,ACE
		{"Orao", "tape.tap", "f", 0},         // F,TAP
		{"VC4000", "game.bin", "f", 0},       // F,BIN
		{"UK101", "prog.txt", "f", 0},        // D0F,TXTBASLOD
		{"Atari5200", "game.a52", "f", 1},    // F1,CARA52BINROM
		{"AcornAtom", "disk.vhd", "s", 0},    // SC0,VHD
		{"CDI", "disc.chd", "s", 0},          // S0,CUECHD
		{"MultiComp", "disk.img", "s", 0},    // S,IMG
		{"MSX", "card.vhd", "s", 0},          // h0SC0,VHD
		{"MSX", "game.rom", "f", 3},          // H1F3,ROM
		{"MSX", "disk.dsk", "s", 1},          // h4S1,DSK
		{"MSX", "tape.cas", "f", 5},          // HBF5,CAS
		{"MSX1", "game.rom", "f", 3},         // H1F3,ROM (FC2 is the FW pack)
		{"Jaguar", "game.jag", "f", 1},       // FS1,JAGJ64ROMBIN
		{"MacPlus", "floppy.dsk", "s", 2},    // S2,DSK Pri Floppy
		{"VIC20", "disk.d64", "s", 1},        // S1,D64G64 #8
		{"AmigaCD32", "disc.chd", "s", 4},    // Minimig maps index 4 to the CD32 drive
		{"NeoGeoPocket", "game.ngp", "f", 4}, // jtframe FS4,ngpngc
		{"NeoGeoPocketColor", "game.ngc", "f", 4},
	}

	for i := range tests {
		tt := tests[i]
		t.Run(tt.core+"/"+tt.file, func(t *testing.T) {
			t.Parallel()

			core, err := catalog.Get(tt.core)
			if err != nil {
				t.Fatal(err)
			}
			params, err := catalog.PathToMGLDef(core, tt.file)
			if err != nil {
				t.Fatal(err)
			}
			if params.Method != tt.method || params.Index != tt.index {
				t.Fatalf("want %s/%d, got %s/%d", tt.method, tt.index, params.Method, params.Index)
			}
		})
	}
}

// MiSTer Floppy's Minimig also loads IPF and SCP images. Core does not index
// them, but loads them into df0 when a custom launcher has added them.
func TestAmigaFloppySlotLoadsCapturedDiskImages(t *testing.T) {
	t.Parallel()

	core, err := catalog.Lookup("Amiga")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(core.Extensions, []string{".adf"}) {
		t.Errorf("Amiga indexes %v, want only .adf", core.Extensions)
	}
	for _, path := range []string{"Disk.ADF", "Disk.ipf", "Disk.scp"} {
		params, err := catalog.PathToMGLDef(core, path)
		if err != nil || params.Method != "f" {
			t.Errorf("PathToMGLDef(%q) = %v, %v, want a file mount", path, params, err)
		}
	}
}
