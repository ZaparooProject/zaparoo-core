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

package arcadedb

import (
	"strings"
	"sync"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/database/tags"
)

// themeErotic is the theme a "* Mature *" category states.
const themeErotic tags.TagValue = "erotic"

// categoryThemes are categories that name no genre but a theme, by the
// theme's name in the vocabulary.
//
//nolint:gochecknoglobals // Static mapping table.
var categoryThemes = map[string]string{
	"handheld / plug n' play tv game / dressing": "fashion",
	"handheld / plug n' play tv game / fashion":  "fashion",
}

// genreTable maps each catver category ArcadeDB reports to the canonical
// genre values it states, most specific first. genreTags adds a value's
// parent ("shmup" for "shmup:v"), so the table lists only the specific value.
// Keys are categoryKey spellings: lower-case, without the "* Mature *" rating
// and the "TTL * " discrete-logic prefix, since both describe the machine
// rather than how it plays.
//
// The families line up with GameDataBase's genres the same way the MiSTer
// arcade catalog's do: a "Shooter" that flies or drives is a shmup split by
// scroll direction, one aimed at targets is shooting, a scrolling "Fighter"
// is a brawler and a one-on-one "Versus" fighter is fighting, "Maze" is
// action:maze, "Ball & Paddle" is action:blockbreaker, "Driving" is racing
// and "Tabletop" is board. Gambling, medal and electromechanical machines are
// parlor games. Bingo played for credits or medals is a parlor game and a
// bingo game; an electromechanical bingo is a pinball-style machine.
//
//nolint:gochecknoglobals // Static mapping table.
var genreTable = sync.OnceValue(func() map[string][]tags.TagValue {
	return map[string][]tags.TagValue{
		"arcade / fortune teller":   {tags.TagGameGenreNotAGame},
		"arcade / physical ability": {tags.TagGameGenreParlor},
		"arcade / pinball":          {tags.TagGameGenreParlorPinball},
		"arcade / skill drop":       {tags.TagGameGenreParlor},
		"arcade / strength tester":  {tags.TagGameGenreParlor},

		"ball & paddle / breakout":       {tags.TagGameGenreActionBlockbreaker},
		"ball & paddle / jump and touch": {tags.TagGameGenreActionBlockbreaker},
		"ball & paddle / misc.":          {tags.TagGameGenreAction},
		"ball & paddle / pong":           {tags.TagGameGenreSportsPingpong},

		// Megatouch-style bartops and touchscreens: a menu of small games.
		"bartop / multi-games":      {tags.TagGameGenreMinigames},
		"touchscreen / multi-games": {tags.TagGameGenreMinigames},

		"board game / backgammon machine":      {tags.TagGameGenreBoardBackgammon},
		"board game / bridge machine":          {tags.TagGameGenreBoardCards},
		"board game / cards":                   {tags.TagGameGenreBoardCards},
		"board game / checker machine":         {tags.TagGameGenreBoardCheckers},
		"board game / chess console":           {tags.TagGameGenreBoardChess},
		"board game / chess machine":           {tags.TagGameGenreBoardChess},
		"board game / chinese's chess machine": {tags.TagGameGenreBoardXiangqi},
		"board game / dame machine":            {tags.TagGameGenreBoard},
		"board game / multi-games":             {tags.TagGameGenreBoard},
		"board game / multi-games machine":     {tags.TagGameGenreBoard},

		"calculator / math game learning": {tags.TagGameGenreNotAGameEducational},
		"card games / solitaire":          {tags.TagGameGenreBoardCards},
		"casino / cards":                  {tags.TagGameGenreBoardCards},

		"climbing / building":        {tags.TagGameGenreAction},
		"climbing / mountain - wall": {tags.TagGameGenreAction},
		"climbing / tree - plant":    {tags.TagGameGenreAction},

		"computer / educational game": {tags.TagGameGenreNotAGameEducational},

		"driving / 1st person":             {tags.TagGameGenreRacing},
		"driving / ambulance guide":        {tags.TagGameGenreRacingDriving},
		"driving / boat":                   {tags.TagGameGenreRacingDriving},
		"driving / catch":                  {tags.TagGameGenreAction},
		"driving / demolition derby":       {tags.TagGameGenreRacingCombat},
		"driving / firetruck guide":        {tags.TagGameGenreRacingDriving},
		"driving / guide and collect":      {tags.TagGameGenreRacingDriving},
		"driving / guide and shoot":        {tags.TagGameGenreRacingCombat},
		"driving / kiddie ride":            {tags.TagGameGenreParlorKiddieride},
		"driving / landing":                {tags.TagGameGenreSimFlight},
		"driving / misc.":                  {tags.TagGameGenreRacing},
		"driving / motorbike":              {tags.TagGameGenreRacing},
		"driving / motorbike (motocross)":  {tags.TagGameGenreRacing, tags.TagGameGenreSportsMotocross},
		"driving / plane":                  {tags.TagGameGenreRacing},
		"driving / race":                   {tags.TagGameGenreRacing},
		"driving / race 1st person":        {tags.TagGameGenreRacing},
		"driving / race bike":              {tags.TagGameGenreRacing},
		"driving / race (chase view)":      {tags.TagGameGenreRacing},
		"driving / race (chase view) bike": {tags.TagGameGenreRacing},
		"driving / race track":             {tags.TagGameGenreRacing},
		"driving / truck guide":            {tags.TagGameGenreRacingDriving},

		"electromechanical / basketball": {
			tags.TagGameGenreParlorMechanical, tags.TagGameGenreSportsBasketball,
		},
		"electromechanical / beat up":              {tags.TagGameGenreParlorMechanical},
		"electromechanical / bingo":                {tags.TagGameGenreParlorMechanical},
		"electromechanical / bowling":              {tags.TagGameGenreParlorMechanical, tags.TagGameGenreParlorBowling},
		"electromechanical / crane machine":        {tags.TagGameGenreNotAGameRedemption},
		"electromechanical / darts":                {tags.TagGameGenreParlorDarts},
		"electromechanical / electronic dartboard": {tags.TagGameGenreParlorDarts},
		"electromechanical / eremeka":              {tags.TagGameGenreParlorMechanical},
		"electromechanical / football quarterback": {
			tags.TagGameGenreParlorMechanical, tags.TagGameGenreSportsFootball,
		},
		"electromechanical / hockey table":     {tags.TagGameGenreParlorMechanical},
		"electromechanical / kids game ride":   {tags.TagGameGenreParlorKiddieride},
		"electromechanical / lightgun shooter": {tags.TagGameGenreParlorMechanical, tags.TagGameGenreShootingGallery},
		"electromechanical / misc.":            {tags.TagGameGenreParlorMechanical},
		"electromechanical / pachinko":         {tags.TagGameGenreParlorPachinko},
		"electromechanical / pinball":          {tags.TagGameGenreParlorPinball},
		"electromechanical / racing":           {tags.TagGameGenreParlorMechanical, tags.TagGameGenreRacing},
		"electromechanical / redemption game":  {tags.TagGameGenreNotAGameRedemption},
		"electromechanical / reels":            {tags.TagGameGenreParlorJackpot},
		"electromechanical / rocking car":      {tags.TagGameGenreParlorKiddieride},
		"electromechanical / roll-down":        {tags.TagGameGenreParlorMechanical},
		"electromechanical / shooter":          {tags.TagGameGenreParlorMechanical, tags.TagGameGenreShootingGallery},
		"electromechanical / shooting":         {tags.TagGameGenreParlorMechanical, tags.TagGameGenreShootingGallery},
		"electromechanical / shuffle":          {tags.TagGameGenreParlorMechanical},
		"electromechanical / skill":            {tags.TagGameGenreParlorMechanical},
		"electromechanical / skill game":       {tags.TagGameGenreParlorMechanical},
		"electromechanical / soccer":           {tags.TagGameGenreParlorMechanical, tags.TagGameGenreSportsSoccer},
		"electromechanical / truck driving":    {tags.TagGameGenreParlorMechanical, tags.TagGameGenreRacingDriving},

		"fighter / 2.5d":                {tags.TagGameGenreBrawler},
		"fighter / 2d":                  {tags.TagGameGenreBrawler},
		"fighter / 3d":                  {tags.TagGameGenreBrawler},
		"fighter / driving vertical":    {tags.TagGameGenreBrawler},
		"fighter / field":               {tags.TagGameGenreAction},
		"fighter / headbutted":          {tags.TagGameGenreAction},
		"fighter / medieval tournament": {tags.TagGameGenreFighting},
		"fighter / versus":              {tags.TagGameGenreFighting},
		"fighter / versus co-op":        {tags.TagGameGenreFighting},
		"fighter / vertical":            {tags.TagGameGenreBrawler},

		"gambling / bingo":               {tags.TagGameGenreParlor, tags.TagGameGenreBoardBingo},
		"gambling / blackjack":           {tags.TagGameGenreParlor, tags.TagGameGenreBoardCards},
		"gambling / cards":               {tags.TagGameGenreParlor, tags.TagGameGenreBoardCards},
		"gambling / cycling":             {tags.TagGameGenreParlor},
		"gambling / dice":                {tags.TagGameGenreParlor},
		"gambling / horse racing":        {tags.TagGameGenreParlor},
		"gambling / logic":               {tags.TagGameGenreParlor},
		"gambling / lottery":             {tags.TagGameGenreParlor},
		"gambling / misc.":               {tags.TagGameGenreParlor},
		"gambling / multi-games":         {tags.TagGameGenreParlor},
		"gambling / multiplay":           {tags.TagGameGenreParlor},
		"gambling / quiz":                {tags.TagGameGenreParlor, tags.TagGameGenreQuiz},
		"gambling / racing":              {tags.TagGameGenreParlor},
		"gambling / roulette":            {tags.TagGameGenreParlor},
		"gambling / skill game":          {tags.TagGameGenreParlor},
		"gambling / stone-scissor-paper": {tags.TagGameGenreParlor, tags.TagGameGenreBoardJankenpon},
		"gambling / unknown":             {tags.TagGameGenreParlor},

		"handheld / chess console":             {tags.TagGameGenreBoardChess},
		"handheld / educational computer":      {tags.TagGameGenreNotAGameEducational},
		"handheld / educational game":          {tags.TagGameGenreNotAGameEducational},
		"handheld / home drawing console":      {tags.TagGameGenreNotAGameDrawing},
		"handheld / pet toy":                   {tags.TagGameGenreSimPet},
		"handheld / pocket backgammon":         {tags.TagGameGenreBoardBackgammon},
		"handheld / pocket electronic drawing": {tags.TagGameGenreNotAGameDrawing},
		"handheld / virtual pet toy":           {tags.TagGameGenreSimPet},

		"handheld / plug n' play tv game / action":           {tags.TagGameGenreAction},
		"handheld / plug n' play tv game / adventure":        {tags.TagGameGenreAdventure},
		"handheld / plug n' play tv game / aero-step":        {tags.TagGameGenreSports},
		"handheld / plug n' play tv game / air hockey":       {tags.TagGameGenreParlor},
		"handheld / plug n' play tv game / baseball":         {tags.TagGameGenreSportsBaseball},
		"handheld / plug n' play tv game / basketball":       {tags.TagGameGenreSportsBasketball},
		"handheld / plug n' play tv game / board game":       {tags.TagGameGenreBoard},
		"handheld / plug n' play tv game / bowling":          {tags.TagGameGenreParlorBowling},
		"handheld / plug n' play tv game / boxe":             {tags.TagGameGenreSportsBoxing},
		"handheld / plug n' play tv game / cards":            {tags.TagGameGenreBoardCards},
		"handheld / plug n' play tv game / casino":           {tags.TagGameGenreParlor, tags.TagGameGenreParlorCasino},
		"handheld / plug n' play tv game / cooking":          {tags.TagGameGenreSimCooking},
		"handheld / plug n' play tv game / criket":           {tags.TagGameGenreSportsCricket},
		"handheld / plug n' play tv game / dance":            {tags.TagGameGenreRhythmDance},
		"handheld / plug n' play tv game / driving":          {tags.TagGameGenreRacing},
		"handheld / plug n' play tv game / drum":             {tags.TagGameGenreRhythm},
		"handheld / plug n' play tv game / educational game": {tags.TagGameGenreNotAGameEducational},
		"handheld / plug n' play tv game / fighting":         {tags.TagGameGenreFighting},
		"handheld / plug n' play tv game / fishing":          {tags.TagGameGenreSimFishing},
		"handheld / plug n' play tv game / fitness":          {tags.TagGameGenreSports},
		"handheld / plug n' play tv game / football":         {tags.TagGameGenreSportsFootball},
		"handheld / plug n' play tv game / game show":        {tags.TagGameGenreQuiz},
		// catver's spelling of golf for one set.
		"handheld / plug n' play tv game / gold":             {tags.TagGameGenreSportsGolf},
		"handheld / plug n' play tv game / golf":             {tags.TagGameGenreSportsGolf},
		"handheld / plug n' play tv game / hunting":          {tags.TagGameGenreShooting},
		"handheld / plug n' play tv game / karaoke":          {tags.TagGameGenreRhythmKaraoke},
		"handheld / plug n' play tv game / mahjong":          {tags.TagGameGenreBoardMahjong},
		"handheld / plug n' play tv game / maze":             {tags.TagGameGenreActionMaze},
		"handheld / plug n' play tv game / mini-golf":        {tags.TagGameGenreSportsGolf},
		"handheld / plug n' play tv game / multi-sport":      {tags.TagGameGenreSports},
		"handheld / plug n' play tv game / music":            {tags.TagGameGenreRhythm},
		"handheld / plug n' play tv game / painting":         {tags.TagGameGenreNotAGameDrawing},
		"handheld / plug n' play tv game / pinball":          {tags.TagGameGenreParlorPinball},
		"handheld / plug n' play tv game / ping pong":        {tags.TagGameGenreSportsPingpong},
		"handheld / plug n' play tv game / puzzle":           {tags.TagGameGenrePuzzle},
		"handheld / plug n' play tv game / quiz":             {tags.TagGameGenreQuiz},
		"handheld / plug n' play tv game / role playing":     {tags.TagGameGenreRPG},
		"handheld / plug n' play tv game / shoot 'em up":     {tags.TagGameGenreShmup},
		"handheld / plug n' play tv game / shooting gallery": {tags.TagGameGenreShootingGallery},
		"handheld / plug n' play tv game / skateboard":       {tags.TagGameGenreSportsSkateboarding},
		"handheld / plug n' play tv game / skateboarding":    {tags.TagGameGenreSportsSkateboarding},
		"handheld / plug n' play tv game / snowboard":        {tags.TagGameGenreSportsSnowboarding},
		"handheld / plug n' play tv game / soccer":           {tags.TagGameGenreSportsSoccer},
		"handheld / plug n' play tv game / sports":           {tags.TagGameGenreSports},
		"handheld / plug n' play tv game / sudoku":           {tags.TagGameGenrePuzzle},
		"handheld / plug n' play tv game / tennis":           {tags.TagGameGenreSportsTennis},
		"handheld / plug n' play tv game / whac-a-mole":      {tags.TagGameGenreParlorMogurataiji},
		"handheld / plug n' play tv game / wrestling":        {tags.TagGameGenreSportsWrestling},

		"luna park / kiddie rides": {tags.TagGameGenreParlorKiddieride},

		"maze / ball guide":     {tags.TagGameGenreActionMaze},
		"maze / blocks":         {tags.TagGameGenreActionMaze},
		"maze / change surface": {tags.TagGameGenreActionMaze},
		"maze / collect":        {tags.TagGameGenreActionMaze},
		"maze / collect & put":  {tags.TagGameGenreActionMaze},
		"maze / cross":          {tags.TagGameGenreActionMaze},
		"maze / defeat enemies": {tags.TagGameGenreActionMaze},
		"maze / digging":        {tags.TagGameGenreActionMaze},
		"maze / driving":        {tags.TagGameGenreActionMaze},
		"maze / escape":         {tags.TagGameGenreActionMaze},
		"maze / fighter":        {tags.TagGameGenreActionMaze},
		"maze / integrate":      {tags.TagGameGenreActionMaze},
		"maze / ladders":        {tags.TagGameGenreActionMaze},
		"maze / misc.":          {tags.TagGameGenreActionMaze},
		"maze / move and sort":  {tags.TagGameGenreActionMaze},
		"maze / outline":        {tags.TagGameGenreActionMaze},
		"maze / paint":          {tags.TagGameGenreActionMaze},
		"maze / run jump":       {tags.TagGameGenreActionMaze},
		"maze / shooter large":  {tags.TagGameGenreActionMaze},
		"maze / shooter small":  {tags.TagGameGenreActionMaze},
		"maze / surround":       {tags.TagGameGenreActionMaze},

		"medal game / action":              {tags.TagGameGenreParlor},
		"medal game / adventure":           {tags.TagGameGenreParlor},
		"medal game / aquarium":            {tags.TagGameGenreParlor},
		"medal game / baseball":            {tags.TagGameGenreParlor, tags.TagGameGenreSportsBaseball},
		"medal game / bingo":               {tags.TagGameGenreParlor, tags.TagGameGenreBoardBingo},
		"medal game / cards":               {tags.TagGameGenreParlor, tags.TagGameGenreBoardCards},
		"medal game / casino":              {tags.TagGameGenreParlor, tags.TagGameGenreParlorCasino},
		"medal game / children's game":     {tags.TagGameGenreParlor},
		"medal game / coin pusher":         {tags.TagGameGenreParlor},
		"medal game / compilation":         {tags.TagGameGenreParlor},
		"medal game / culinary":            {tags.TagGameGenreParlor},
		"medal game / dance":               {tags.TagGameGenreParlor, tags.TagGameGenreRhythmDance},
		"medal game / driving":             {tags.TagGameGenreParlor, tags.TagGameGenreRacing},
		"medal game / fighter":             {tags.TagGameGenreParlor},
		"medal game / horse racing":        {tags.TagGameGenreParlor},
		"medal game / misc.":               {tags.TagGameGenreParlor},
		"medal game / pinball":             {tags.TagGameGenreParlor, tags.TagGameGenreParlorPinball},
		"medal game / powerboat racing":    {tags.TagGameGenreParlor, tags.TagGameGenreRacing},
		"medal game / quiz / roulette":     {tags.TagGameGenreParlor, tags.TagGameGenreQuiz},
		"medal game / race":                {tags.TagGameGenreParlor, tags.TagGameGenreRacing},
		"medal game / roulette":            {tags.TagGameGenreParlor},
		"medal game / shoot":               {tags.TagGameGenreParlor, tags.TagGameGenreShootingGallery},
		"medal game / shooting":            {tags.TagGameGenreParlor, tags.TagGameGenreShootingGallery},
		"medal game / skill":               {tags.TagGameGenreParlor},
		"medal game / slot":                {tags.TagGameGenreParlorJackpot},
		"medal game / sport":               {tags.TagGameGenreParlor, tags.TagGameGenreSports},
		"medal game / stone-scissor-paper": {tags.TagGameGenreParlor, tags.TagGameGenreBoardJankenpon},
		"medal game / target":              {tags.TagGameGenreParlor, tags.TagGameGenreShootingGallery},
		"medal game / timing":              {tags.TagGameGenreParlor},
		"medal game / versus":              {tags.TagGameGenreParlor},
		"medal game / video slot":          {tags.TagGameGenreParlorJackpot},

		"misc. / catch":                 {tags.TagGameGenreAction},
		"misc. / coin pusher":           {tags.TagGameGenreParlor},
		"misc. / dartboard":             {tags.TagGameGenreParlorDarts},
		"misc. / educational game":      {tags.TagGameGenreNotAGameEducational},
		"misc. / electronic board game": {tags.TagGameGenreBoard},
		"misc. / fishing":               {tags.TagGameGenreSimFishing},
		"misc. / gambling board":        {tags.TagGameGenreParlor},
		"misc. / jump and bounce":       {tags.TagGameGenreAction},
		"misc. / mini-games":            {tags.TagGameGenreMinigames},
		"misc. / pachinko":              {tags.TagGameGenreParlorPachinko},
		"misc. / print club":            {tags.TagGameGenreNotAGamePurikura},
		"misc. / response time":         {tags.TagGameGenreParlor},
		"misc. / similar bowling game":  {tags.TagGameGenreParlorBowling},
		"misc. / stress meter":          {tags.TagGameGenreParlor},

		"multigame / gambling board": {tags.TagGameGenreParlor},
		"multigame / mini-games":     {tags.TagGameGenreMinigames},
		"multiplay / mini-games":     {tags.TagGameGenreMinigames},

		"music game / dance":       {tags.TagGameGenreRhythmDance},
		"music game / instruments": {tags.TagGameGenreRhythm},
		"music game / misc.":       {tags.TagGameGenreRhythm},

		"platform / fighter":               {tags.TagGameGenreActionPlatformer},
		"platform / fighter scrolling":     {tags.TagGameGenreActionPlatformer},
		"platform / maze":                  {tags.TagGameGenreActionPlatformer},
		"platform / run jump":              {tags.TagGameGenreActionPlatformer},
		"platform / run, jump & scrolling": {tags.TagGameGenreActionPlatformer},
		"platform / shooter":               {tags.TagGameGenreActionPlatformer},
		"platform / shooter scrolling":     {tags.TagGameGenreActionRunAndGun},

		"puzzle / cards":          {tags.TagGameGenrePuzzle},
		"puzzle / drop":           {tags.TagGameGenrePuzzleDrop},
		"puzzle / match":          {tags.TagGameGenrePuzzle},
		"puzzle / maze":           {tags.TagGameGenrePuzzle},
		"puzzle / misc.":          {tags.TagGameGenrePuzzle},
		"puzzle / multi-games":    {tags.TagGameGenrePuzzle},
		"puzzle / outline":        {tags.TagGameGenrePuzzle},
		"puzzle / paint":          {tags.TagGameGenrePuzzle},
		"puzzle / reconstruction": {tags.TagGameGenrePuzzle},
		"puzzle / sliding":        {tags.TagGameGenrePuzzleMind},
		// Connect Four and its clones.
		"puzzle / solved game": {tags.TagGameGenreBoard},
		"puzzle / toss":        {tags.TagGameGenrePuzzle},

		// The language a quiz asks its questions in is not written as a lang tag
		// here; ArcadeDB's languages field already gives it.
		"quiz / hangman game":           {tags.TagGameGenreQuiz},
		"quiz / questions in asian":     {tags.TagGameGenreQuiz},
		"quiz / questions in chinese":   {tags.TagGameGenreQuiz},
		"quiz / questions in english":   {tags.TagGameGenreQuiz},
		"quiz / questions in french":    {tags.TagGameGenreQuiz},
		"quiz / questions in german":    {tags.TagGameGenreQuiz},
		"quiz / questions in greek":     {tags.TagGameGenreQuiz},
		"quiz / questions in italian":   {tags.TagGameGenreQuiz},
		"quiz / questions in japanese":  {tags.TagGameGenreQuiz},
		"quiz / questions in korean":    {tags.TagGameGenreQuiz},
		"quiz / questions in norwegian": {tags.TagGameGenreQuiz},
		"quiz / questions in spanish":   {tags.TagGameGenreQuiz},

		"redemption game / action":        {tags.TagGameGenreNotAGameRedemption},
		"redemption game / cards game":    {tags.TagGameGenreNotAGameRedemption},
		"redemption game / claw machine":  {tags.TagGameGenreNotAGameRedemption},
		"redemption game / crane machine": {tags.TagGameGenreNotAGameRedemption},
		"redemption game / dog puppies":   {tags.TagGameGenreNotAGameRedemption},
		"redemption game / driving":       {tags.TagGameGenreNotAGameRedemption},
		"redemption game / fishing":       {tags.TagGameGenreNotAGameRedemption},
		"redemption game / flying":        {tags.TagGameGenreNotAGameRedemption},
		"redemption game / mini-games":    {tags.TagGameGenreNotAGameRedemption},
		"redemption game / misc.":         {tags.TagGameGenreNotAGameRedemption},
		"redemption game / pinball":       {tags.TagGameGenreNotAGameRedemption},
		"redemption game / reaction":      {tags.TagGameGenreNotAGameRedemption},
		"redemption game / shooter":       {tags.TagGameGenreNotAGameRedemption},
		"redemption game / slot":          {tags.TagGameGenreNotAGameRedemption},
		"redemption game / soccer":        {tags.TagGameGenreNotAGameRedemption},

		"shooter / 1st person": {tags.TagGameGenreShooting},
		"shooter / 3rd person": {tags.TagGameGenreAction},
		// Pang and Pooyan: a fixed player aiming upward, not target shooting.
		"shooter / balloon popping":      {tags.TagGameGenreAction},
		"shooter / command":              {tags.TagGameGenreShooting},
		"shooter / driving":              {tags.TagGameGenreRacingCombat},
		"shooter / driving 1st person":   {tags.TagGameGenreShooting},
		"shooter / driving (chase view)": {tags.TagGameGenreRacingCombat},
		"shooter / driving diagonal":     {tags.TagGameGenreShmupIsometric},
		"shooter / driving horizontal":   {tags.TagGameGenreShmupHorizontal},
		"shooter / driving vertical":     {tags.TagGameGenreShmupVertical},
		"shooter / field":                {tags.TagGameGenreShmup},
		"shooter / firelock":             {tags.TagGameGenreShooting},
		"shooter / flying":               {tags.TagGameGenreShmup},
		"shooter / flying (chase view)":  {tags.TagGameGenreShmup},
		"shooter / flying 1st person":    {tags.TagGameGenreShooting},
		"shooter / flying diagonal":      {tags.TagGameGenreShmupIsometric},
		"shooter / flying horizontal":    {tags.TagGameGenreShmupHorizontal},
		"shooter / flying vertical":      {tags.TagGameGenreShmupVertical},
		"shooter / gallery":              {tags.TagGameGenreShootingGallery},
		"shooter / gun":                  {tags.TagGameGenreShooting},
		"shooter / light gun":            {tags.TagGameGenreShooting},
		"shooter / misc. horizontal":     {tags.TagGameGenreShmupHorizontal},
		"shooter / misc. vertical":       {tags.TagGameGenreShmupVertical},
		"shooter / motorbike":            {tags.TagGameGenreRacingCombat},
		"shooter / reels":                {tags.TagGameGenreShooting},
		"shooter / rifle":                {tags.TagGameGenreShooting},
		"shooter / submarine":            {tags.TagGameGenreShooting},
		// Battlezone and its successors: first-person tank combat.
		"shooter / tank driving": {tags.TagGameGenreShooting},
		"shooter / target":       {tags.TagGameGenreShootingGallery},
		"shooter / underwater":   {tags.TagGameGenreShooting},
		"shooter / versus":       {tags.TagGameGenreShooting},
		"shooter / walking":      {tags.TagGameGenreActionRunAndGun},

		"simulation / pet management simulation": {tags.TagGameGenreSimPet},

		"slot machine / reels":      {tags.TagGameGenreParlorJackpot},
		"slot machine / video slot": {tags.TagGameGenreParlorJackpot},

		"sports / arm wrestling":    {tags.TagGameGenreSports},
		"sports / baseball":         {tags.TagGameGenreSportsBaseball},
		"sports / basketball":       {tags.TagGameGenreSportsBasketball},
		"sports / bowling":          {tags.TagGameGenreParlorBowling},
		"sports / boxing":           {tags.TagGameGenreSportsBoxing},
		"sports / bull fighting":    {tags.TagGameGenreSports},
		"sports / canoe":            {tags.TagGameGenreSportsKayak},
		"sports / cards":            {tags.TagGameGenreSports},
		"sports / darts":            {tags.TagGameGenreParlorDarts},
		"sports / dodgeball":        {tags.TagGameGenreSportsDodgeball},
		"sports / fishing":          {tags.TagGameGenreSimFishing},
		"sports / football":         {tags.TagGameGenreSportsFootball},
		"sports / golf":             {tags.TagGameGenreSportsGolf},
		"sports / gun":              {tags.TagGameGenreShooting},
		"sports / handball":         {tags.TagGameGenreSports},
		"sports / hang gliding":     {tags.TagGameGenreSports},
		"sports / hockey":           {tags.TagGameGenreSportsHockey},
		"sports / horse racing":     {tags.TagGameGenreSports},
		"sports / horseshoes":       {tags.TagGameGenreSports},
		"sports / mini-golf":        {tags.TagGameGenreSportsGolf},
		"sports / misc.":            {tags.TagGameGenreSports},
		"sports / multiplay":        {tags.TagGameGenreSports},
		"sports / ping pong":        {tags.TagGameGenreSportsPingpong},
		"sports / pool":             {tags.TagGameGenreParlorBilliards},
		"sports / roller":           {tags.TagGameGenreSportsRoller},
		"sports / rugby football":   {tags.TagGameGenreSportsRugby},
		"sports / shooting gallery": {tags.TagGameGenreShootingGallery},
		"sports / shuffleboard":     {tags.TagGameGenreParlor},
		"sports / skateboarding":    {tags.TagGameGenreSportsSkateboarding},
		"sports / skiing":           {tags.TagGameGenreSportsSkiing},
		"sports / skydiving":        {tags.TagGameGenreSports},
		"sports / soccer":           {tags.TagGameGenreSportsSoccer},
		"sports / sumo":             {tags.TagGameGenreSportsSumo},
		"sports / swimming":         {tags.TagGameGenreSportsSwimming},
		"sports / tennis":           {tags.TagGameGenreSportsTennis},
		"sports / track & field":    {tags.TagGameGenreSports},
		"sports / volley - soccer":  {tags.TagGameGenreSports},
		"sports / volleyball":       {tags.TagGameGenreSportsVolleyball},
		"sports / weightlifting":    {tags.TagGameGenreSports},
		"sports / wrestling":        {tags.TagGameGenreSportsWrestling},

		"tabletop / cards":                   {tags.TagGameGenreBoardCards},
		"tabletop / chinese's chess machine": {tags.TagGameGenreBoardXiangqi},
		"tabletop / go":                      {tags.TagGameGenreBoardGo},
		"tabletop / hanafuda":                {tags.TagGameGenreBoardHanafuda},
		"tabletop / mahjong":                 {tags.TagGameGenreBoardMahjong},
		"tabletop / match":                   {tags.TagGameGenrePuzzle},
		"tabletop / misc.":                   {tags.TagGameGenreBoard},
		"tabletop / multi-games":             {tags.TagGameGenreBoard},
		"tabletop / multiplay":               {tags.TagGameGenreBoard},
		"tabletop / othello - reversi":       {tags.TagGameGenreBoardOthello},
		"tabletop / renju":                   {tags.TagGameGenreBoardRenju},
		// Shanghai is tile-matching solitaire played with mahjong tiles.
		"tabletop / shanghai": {tags.TagGameGenrePuzzle},
		"tabletop / shougi":   {tags.TagGameGenreBoardShougi},

		"utilities / test rom": {tags.TagGameGenreNotAGameTest},
		"utilities / tester":   {tags.TagGameGenreNotAGameTest},

		"whac-a-mole / fighter":   {tags.TagGameGenreParlorMogurataiji},
		"whac-a-mole / footsteps": {tags.TagGameGenreParlorMogurataiji},
		"whac-a-mole / gun":       {tags.TagGameGenreParlorMogurataiji},
		"whac-a-mole / hammer":    {tags.TagGameGenreParlorMogurataiji},
		"whac-a-mole / maze":      {tags.TagGameGenreParlorMogurataiji},
		"whac-a-mole / shooter":   {tags.TagGameGenreParlorMogurataiji},
	}
})

// notGenres are categories that deliberately write no genre. They are
// dropped without being reported as unmapped.
//
//nolint:gochecknoglobals // Static lookup set.
var notGenres = sync.OnceValue(func() map[string]string {
	return map[string]string{
		"arcade / unknown":                              "says nothing about how the game plays",
		"bartop / misc.":                                "says nothing about how the game plays",
		"fighter / compilation":                         "a compilation of unrelated games has no one genre",
		"fighter / misc.":                               "does not say whether it is a brawler or a versus fighter",
		"medal game / quiz":                             "says nothing beyond the parlor genre the family gives",
		"misc. / demo":                                  "a demonstration loop, not a game",
		"misc. / electronic game":                       "says nothing about how the game plays",
		"misc. / hot-air balloon":                       "names a theme, not how the game plays",
		"misc. / love test":                             "a novelty fortune machine",
		"misc. / multiplay":                             "says nothing about how the game plays",
		"misc. / prediction":                            "a novelty fortune machine",
		"misc. / shoot":                                 "a photo booth, not a shooting game",
		"misc. / shoot photos":                          "a photo booth, not a shooting game",
		"misc. / unknown":                               "says nothing about how the game plays",
		"misc. / unknown arcade game":                   "says nothing about how the game plays",
		"misc. / versus":                                "says nothing about how the game plays",
		"multigame / compilation":                       "a compilation of unrelated games has no one genre",
		"multigame / misc.":                             "a compilation of unrelated games has no one genre",
		"multiplay / compilation":                       "a compilation of unrelated games has no one genre",
		"multiplay / misc.":                             "a compilation of unrelated games has no one genre",
		"non arcade / unknown":                          "says nothing about how the game plays",
		"shooter":                                       "does not say whether it is a shmup or a shooting game",
		"shooter / 2.5d":                                "does not say whether it is a shmup or a shooting game",
		"shooter / factory check server":                "factory test equipment, not a game",
		"shooter / misc.":                               "does not say whether it is a shmup or a shooting game",
		"shooter / outline":                             "does not say how the game plays",
		"touchscreen / misc.":                           "says nothing about how the game plays",
		"tv bundle / multi-games":                       "a compilation of unrelated games has no one genre",
		"handheld / dedicated game":                     "says nothing about how the game plays",
		"handheld / electronic game":                    "says nothing about how the game plays",
		"handheld / electronic lcd game":                "says nothing about how the game plays",
		"handheld / multi-games":                        "a compilation of unrelated games has no one genre",
		"handheld / plug n' play tv game":               "says nothing about how the game plays",
		"handheld / pocket electronic game":             "says nothing about how the game plays",
		"handheld / plug n' play tv game / compilation": "a compilation of unrelated games has no one genre",
		"handheld / plug n' play tv game / misc.":       "says nothing about how the game plays",
		"handheld / plug n' play tv game / multi-games": "a compilation of unrelated games has no one genre",
		// TODO: these plug-and-play themes have no genre value. Dress-up games
		// write theme:fashion through categoryThemes.
		"handheld / plug n' play tv game / building":  "no genre value for construction toys",
		"handheld / plug n' play tv game / dressing":  "no genre value for dress-up games",
		"handheld / plug n' play tv game / fashion":   "no genre value for dress-up games",
		"handheld / plug n' play tv game / reader":    "no genre value for reading toys",
		"handheld / plug n' play tv game / storybook": "no genre value for reading toys",
		"handheld / plug n' play tv game / trail":     "does not say how the game plays",
		"handheld / plug n' play tv game / tv show":   "names a licence, not how the game plays",
		"handheld / plug n' play tv game / shooter":   "does not say whether it is a shmup or a shooting game",
		"watch / lcd game":                            "says nothing about how the game plays",
	}
})

// deviceFamilies are catver families of machines that are not games:
// computers, consoles, instruments and appliances MAME emulates. Their
// categories write no genre unless genreTable lists one, and are not
// reported as unmapped.
//
//nolint:gochecknoglobals // Static lookup set.
var deviceFamilies = sync.OnceValue(func() map[string]string {
	return map[string]string{
		"calculator":                   "a calculator",
		"computer":                     "a computer",
		"computer graphic workstation": "a workstation",
		"digital camera":               "a camera",
		"digital simulator":            "a screen ornament",
		"electromechanical":            "the machine's utilities, not a game",
		"game console":                 "a console, not one game",
		"game console/computer":        "a console, not one game",
		"handheld":                     "a handheld device, not one game",
		"medical equipment":            "medical equipment",
		"misc.":                        "an appliance",
		"music player":                 "a music player",
		"musical instrument":           "a musical instrument",
		"musical instrument accessory": "a musical instrument accessory",
		"player":                       "a disc player",
		"printer":                      "a printer",
		"radio":                        "a radio",
		"road indicator":               "a road sign",
		"robot":                        "a robot toy",
		"simulation":                   "a sound system",
		"system":                       "a BIOS or device, not a game",
		"tablet":                       "a tablet",
		"telephone":                    "a telephone",
		"utilities":                    "a utility or appliance",
	}
})

// categoryKey folds a catver category onto its genreTable key and reports
// whether it carried the "* Mature *" rating.
func categoryKey(category string) (key string, mature bool) {
	key = strings.ToLower(strings.Join(strings.Fields(category), " "))
	if cut, found := strings.CutSuffix(key, "* mature *"); found {
		key, mature = strings.TrimSpace(cut), true
	}
	key = strings.TrimSpace(strings.TrimPrefix(key, "ttl * "))
	return key, mature
}

// family is a category key's family: the part before the first " / ".
func family(key string) string {
	f, _, _ := strings.Cut(key, " / ")
	return f
}

// genreTags resolves a category to its genre values, each followed by its
// parent where the canonical list has one. known is false for a category in
// none of the tables, which the caller reports.
func genreTags(key string) (values []tags.TagValue, known bool) {
	if key == "" {
		return nil, true
	}
	mapped, ok := genreTable()[key]
	if !ok {
		if _, skip := notGenres()[key]; skip {
			return nil, true
		}
		_, device := deviceFamilies()[family(key)]
		return nil, device
	}
	for _, value := range mapped {
		values = appendNew(values, value)
		if parent, _, nested := strings.Cut(string(value), ":"); nested &&
			tags.IsCanonicalValue(tags.TagTypeGenre, tags.TagValue(parent)) {
			values = appendNew(values, tags.TagValue(parent))
		}
	}
	return values, true
}

func appendNew(values []tags.TagValue, value tags.TagValue) []tags.TagValue {
	for _, existing := range values {
		if existing == value {
			return values
		}
	}
	return append(values, value)
}

// CategoryGenres maps a catver category, as MAME catalogs write it
// ("Maze / Shooter Small", "Tabletop / Mahjong * Mature *"), onto genre
// values. mature reports a mature category; known is false for a category
// the table does not cover, which the caller reports.
func CategoryGenres(category string) (values []tags.TagValue, mature, known bool) {
	key, mature := categoryKey(category)
	values, known = genreTags(key)
	return values, mature, known
}

// PlayerModes reads nplayers.ini modes ("2P sim", "4P alt / 2P sim") into
// player values. ok is false for a value it cannot read.
func PlayerModes(nplayers string) (values []tags.TagValue, ok bool) {
	return playerTags(nplayers, 0)
}
