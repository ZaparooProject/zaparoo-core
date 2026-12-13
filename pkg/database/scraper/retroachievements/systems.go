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

package retroachievements

import (
	"slices"
	"sync"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/systemdefs"
)

// hashMethod is how RetroAchievements identifies a console's files.
type hashMethod int

const (
	// hashNone means no hash is computed here; files match by title only.
	hashNone hashMethod = iota
	// hashWhole is the MD5 of the first 64 MiB of the file.
	hashWhole
	hashNES
	hash7800
	hashLynx
	hashPCE
	hashSNES
	hashSCV
	hashN64
	hashNDS
	hashArcade
	hashArduboy
	hashFMTowns
	hashPSX
	hashPS2
	hashSegaCD
	hashPSP
	hashNeoGeoCD
	hashGameCube
	hashPCECD
	hashPCFX
	hash3DO
	hashDreamcast
	hashJaguarCD
	hashPS3
	hashWii
	hashMSDOS
	hashZeebo
	hash3DS
)

// console is one RetroAchievements console and how its files are hashed.
type console struct {
	id   int
	hash hashMethod
}

// consoles maps Core system IDs to RetroAchievements consoles. Variants that
// run the same games as another system (2-player cores, MSU-1 and Genesis
// Plus cores) share that system's console. RetroAchievements files every
// FinalBurn Neo arcade board's games under one Arcade console, so the boards
// FinalBurn Neo emulates share it.
//
// A 3DS title encrypted with the console's keys matches by title only: its
// hash decrypts the game, and those keys are not public.
//
//nolint:gochecknoglobals // Static mapping table.
var consoles = sync.OnceValue(func() map[string]console {
	return map[string]console{
		systemdefs.SystemGenesis:                {1, hashWhole},
		systemdefs.SystemGenesisMSU:             {1, hashWhole},
		systemdefs.SystemGenesisPlus:            {1, hashWhole},
		systemdefs.SystemNintendo64:             {2, hashN64},
		systemdefs.SystemSNES:                   {3, hashSNES},
		systemdefs.SystemSNESMSU1:               {3, hashSNES},
		systemdefs.SystemGameboy:                {4, hashWhole},
		systemdefs.SystemGameboy2P:              {4, hashWhole},
		systemdefs.SystemSuperGameboy:           {4, hashWhole},
		systemdefs.SystemGBA:                    {5, hashWhole},
		systemdefs.SystemGBA2P:                  {5, hashWhole},
		systemdefs.SystemGameboyColor:           {6, hashWhole},
		systemdefs.SystemNES:                    {7, hashNES},
		systemdefs.SystemTurboGrafx16:           {8, hashPCE},
		systemdefs.SystemSuperGrafx:             {8, hashPCE},
		systemdefs.SystemMegaCD:                 {9, hashSegaCD},
		systemdefs.SystemSega32X:                {10, hashWhole},
		systemdefs.SystemMasterSystem:           {11, hashWhole},
		systemdefs.SystemPSX:                    {12, hashPSX},
		systemdefs.SystemAtariLynx:              {13, hashLynx},
		systemdefs.SystemAtariLynx2P:            {13, hashLynx},
		systemdefs.SystemNeoGeoPocket:           {14, hashWhole},
		systemdefs.SystemNeoGeoPocketColor:      {14, hashWhole},
		systemdefs.SystemGameGear:               {15, hashWhole},
		systemdefs.SystemGameGear2P:             {15, hashWhole},
		systemdefs.SystemGameCube:               {16, hashGameCube},
		systemdefs.SystemJaguar:                 {17, hashWhole},
		systemdefs.SystemNDS:                    {18, hashNDS},
		systemdefs.SystemWii:                    {19, hashWii},
		systemdefs.SystemPS2:                    {21, hashPS2},
		systemdefs.SystemOdyssey2:               {23, hashWhole},
		systemdefs.SystemPokemonMini:            {24, hashWhole},
		systemdefs.SystemAtari2600:              {25, hashWhole},
		systemdefs.SystemDOS:                    {26, hashMSDOS},
		systemdefs.SystemArcade:                 {27, hashArcade},
		systemdefs.SystemNeoGeo:                 {27, hashArcade},
		systemdefs.SystemNeoGeoMVS:              {27, hashArcade},
		systemdefs.SystemCave68000:              {27, hashArcade},
		systemdefs.SystemCPS1:                   {27, hashArcade},
		systemdefs.SystemCPS2:                   {27, hashArcade},
		systemdefs.SystemCPS3:                   {27, hashArcade},
		systemdefs.SystemIremM72:                {27, hashArcade},
		systemdefs.SystemIremM92:                {27, hashArcade},
		systemdefs.SystemJalecoMegaSystem1:      {27, hashArcade},
		systemdefs.SystemNamcoSystem1:           {27, hashArcade},
		systemdefs.SystemPGM:                    {27, hashArcade},
		systemdefs.SystemSegaSystem16:           {27, hashArcade},
		systemdefs.SystemSegaSystem18:           {27, hashArcade},
		systemdefs.SystemTaitoF2:                {27, hashArcade},
		systemdefs.SystemVirtualBoy:             {28, hashWhole},
		systemdefs.SystemMSX:                    {29, hashWhole},
		systemdefs.SystemMSX1:                   {29, hashWhole},
		systemdefs.SystemMSX2:                   {29, hashWhole},
		systemdefs.SystemMSX2Plus:               {29, hashWhole},
		systemdefs.SystemC64:                    {30, hashWhole},
		systemdefs.SystemOric:                   {32, hashWhole},
		systemdefs.SystemSG1000:                 {33, hashWhole},
		systemdefs.SystemAmstrad:                {37, hashWhole},
		systemdefs.SystemAppleII:                {38, hashWhole},
		systemdefs.SystemSaturn:                 {39, hashSegaCD},
		systemdefs.SystemDreamcast:              {40, hashDreamcast},
		systemdefs.SystemPSP:                    {41, hashPSP},
		systemdefs.System3DO:                    {43, hash3DO},
		systemdefs.SystemColecoVision:           {44, hashWhole},
		systemdefs.SystemIntellivision:          {45, hashWhole},
		systemdefs.SystemVectrex:                {46, hashWhole},
		systemdefs.SystemPC88:                   {47, hashWhole},
		systemdefs.SystemPCFX:                   {49, hashPCFX},
		systemdefs.SystemAtari5200:              {50, hashWhole},
		systemdefs.SystemAtari7800:              {51, hash7800},
		systemdefs.SystemWonderSwan:             {53, hashWhole},
		systemdefs.SystemWonderSwanColor:        {53, hashWhole},
		systemdefs.SystemSuperCassetteVision:    {55, hashSCV},
		systemdefs.SystemNeoGeoCD:               {56, hashNeoGeoCD},
		systemdefs.SystemChannelF:               {57, hashWhole},
		systemdefs.SystemFMTowns:                {58, hashFMTowns},
		systemdefs.SystemZXSpectrum:             {59, hashWhole},
		systemdefs.System3DS:                    {62, hash3DS},
		systemdefs.SystemSuperVision:            {63, hashWhole},
		systemdefs.SystemTIC80:                  {65, hashWhole},
		systemdefs.SystemMegaDuck:               {69, hashWhole},
		systemdefs.SystemZeebo:                  {70, hashZeebo},
		systemdefs.SystemArduboy:                {71, hashArduboy},
		systemdefs.SystemWASM4:                  {72, hashWhole},
		systemdefs.SystemArcadia:                {73, hashWhole},
		systemdefs.SystemVC4000:                 {74, hashWhole},
		systemdefs.SystemElektorTVGamesComputer: {75, hashWhole},
		systemdefs.SystemTurboGrafx16CD:         {76, hashPCECD},
		systemdefs.SystemJaguarCD:               {77, hashJaguarCD},
		systemdefs.SystemUzebox:                 {80, hashWhole},
		systemdefs.SystemFDS:                    {81, hashNES},
		systemdefs.SystemPS3:                    {82, hashPS3},
	}
})

// consoleFor returns the console a Core system's games are listed under.
func consoleFor(systemID string) (console, bool) {
	c, ok := consoles()[systemID]
	return c, ok
}

// SupportedSystems returns the Core system IDs RetroAchievements lists games
// for.
func SupportedSystems() []string {
	ids := make([]string, 0, len(consoles()))
	for id := range consoles() {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	return ids
}
