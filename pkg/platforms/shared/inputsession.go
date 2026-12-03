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

package shared

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/inputmacro"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/linuxinput/gamepadmap"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/linuxinput/keyboardmap"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms"
	"github.com/rs/zerolog/log"
)

type inputMacroAction = inputmacro.Action

const (
	inputMacroNone        = inputmacro.ActionNone
	inputMacroDelay       = inputmacro.ActionDelay
	inputMacroPress       = inputmacro.ActionPress
	inputMacroRelease     = inputmacro.ActionRelease
	inputMacroHold        = inputmacro.ActionHold
	maxInputMacroDuration = 30 * time.Second
)

type parsedInputMacro struct {
	name     string
	duration string
	action   inputMacroAction
}

// maxSessionKeyboardHolds bounds the distinct key combinations one session can
// hold at once. A hold is remembered until its release or the session's, and a
// combo can name any set of keys, so without a cap a client could spend one
// request turning a few KB of macro into tens of MB of state that lives as
// long as its WebSocket. The physical keyboard has around a hundred keys, so
// this is far more than anything driving a real device needs.
const maxSessionKeyboardHolds = 128

// ErrTooManyKeyboardHolds is returned when a session asks to hold a key
// combination past maxSessionKeyboardHolds.
var ErrTooManyKeyboardHolds = errors.New("too many held key combinations")

// heldInputState is the input one session holds across requests. A keyboard
// hold is a list of keys pressed together, such as Shift and a letter, and is
// identified by that list. keyboard counts how many of the session's holds
// need each key, so a shared modifier stays down until the last one lets go.
// autoGamepad records which target each automatic gamepad press went to, so
// its automatic release ends that press even if the session also holds the
// same button on another target.
type heldInputState struct {
	keyboardHolds map[string][]int
	keyboard      map[int]int
	gamepad       map[gamepadKey]struct{}
	autoGamepad   map[int]gamepadKey
}

// keyboardHoldID names a hold by the keys it needs, whatever order the token
// listed them in, so {release:shift+ctrl+a} ends the hold {press:ctrl+shift+a}
// started. The caller keeps its own slice in press order for the release.
func keyboardHoldID(codes []int) string {
	canonical := slices.Clone(codes)
	slices.Sort(canonical)

	var b strings.Builder
	for i, code := range canonical {
		if i > 0 {
			_ = b.WriteByte('+')
		}
		_, _ = b.WriteString(strconv.Itoa(code))
	}
	return b.String()
}

type inputSession struct {
	input  *InputManager
	closed bool
}

// NewInputSession creates an isolated owner for input held across API requests.
func (l *InputManager) NewInputSession() platforms.InputSession {
	return &inputSession{input: l}
}

func (s *inputSession) KeyboardPressSequence(
	ctx context.Context,
	args []string,
	interKeyDelay time.Duration,
) error {
	s.input.sequenceMu.Lock()
	defer s.input.sequenceMu.Unlock()

	if s.inputSessionClosed() {
		return errors.New("input session is closed")
	}

	err := s.input.keyboardPressSequenceLocked(ctx, args, interKeyDelay, s)
	if err == nil {
		return nil
	}
	return errors.Join(err, s.input.releaseInputSession(s))
}

func (s *inputSession) GamepadPressSequence(
	ctx context.Context,
	target platforms.GamepadTarget,
	args []string,
	interKeyDelay time.Duration,
) error {
	s.input.sequenceMu.Lock()
	defer s.input.sequenceMu.Unlock()

	if s.inputSessionClosed() {
		return errors.New("input session is closed")
	}

	err := s.input.gamepadPressSequenceLocked(ctx, target, args, interKeyDelay, s)
	if err == nil {
		return nil
	}
	return errors.Join(err, s.input.releaseInputSession(s))
}

func (s *inputSession) inputSessionClosed() bool {
	s.input.inputMu.Lock()
	defer s.input.inputMu.Unlock()
	return s.closed
}

func (s *inputSession) ReleaseAll() error {
	s.input.inputMu.Lock()
	defer s.input.inputMu.Unlock()

	s.closed = true
	return s.input.releaseInputSessionLocked(s)
}

func parseInputMacroToken(token string) (parsedInputMacro, bool) {
	control := inputmacro.ClassifyControl(token)
	switch control.Action {
	case inputMacroNone:
		return parsedInputMacro{}, false
	case inputMacroDelay:
		return parsedInputMacro{action: control.Action, duration: control.Value}, true
	case inputMacroPress, inputMacroRelease:
		return parsedInputMacro{action: control.Action, name: control.Value}, true
	case inputMacroHold:
		name, duration := inputmacro.SplitHold(control.Value)
		return parsedInputMacro{action: control.Action, name: name, duration: duration}, true
	default:
		return parsedInputMacro{}, false
	}
}

func parseBoundedInputMacroDuration(value string) (time.Duration, error) {
	duration, err := parseMacroDuration(value)
	if err != nil {
		return 0, err
	}
	if duration < 0 || duration > maxInputMacroDuration {
		return 0, fmt.Errorf("duration %q must be between 0 and %s", value, maxInputMacroDuration)
	}
	return duration, nil
}

func sleepInputContext(ctx context.Context, duration time.Duration) error {
	if duration <= 0 {
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
			return nil
		}
	}

	timer := time.NewTimer(duration)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func (l *InputManager) ensureInputStateLocked() {
	if l.inputSessions == nil {
		l.inputSessions = make(map[*inputSession]*heldInputState)
	}
	if l.keyboardRefs == nil {
		l.keyboardRefs = make(map[int]int)
	}
	if l.gamepadRefs == nil {
		l.gamepadRefs = make(map[gamepadKey]int)
	}
}

func (l *InputManager) sessionStateLocked(session *inputSession) *heldInputState {
	l.ensureInputStateLocked()
	state, ok := l.inputSessions[session]
	if !ok {
		state = &heldInputState{
			keyboardHolds: make(map[string][]int),
			keyboard:      make(map[int]int),
			gamepad:       make(map[gamepadKey]struct{}),
			autoGamepad:   make(map[int]gamepadKey),
		}
		l.inputSessions[session] = state
	}
	return state
}

func (l *InputManager) keyboardDownLocked(code int) error {
	l.ensureInputStateLocked()
	if l.keyboardRefs[code] > 0 {
		l.keyboardRefs[code]++
		return nil
	}
	if l.kbd == nil {
		return errors.New("virtual keyboard is disabled")
	}
	if err := l.kbd.KeyDown(code); err != nil {
		return fmt.Errorf("key down %d: %w", code, err)
	}
	l.keyboardRefs[code] = 1
	return nil
}

func (l *InputManager) keyboardUpLocked(code int) error {
	count := l.keyboardRefs[code]
	if count == 0 {
		return nil
	}
	if count > 1 {
		l.keyboardRefs[code] = count - 1
		return nil
	}
	if l.kbd == nil {
		return errors.New("virtual keyboard is disabled")
	}
	if err := l.kbd.KeyUp(code); err != nil {
		return fmt.Errorf("key up %d: %w", code, err)
	}
	delete(l.keyboardRefs, code)
	return nil
}

func (l *InputManager) gamepadDownLocked(key gamepadKey) error {
	l.ensureInputStateLocked()
	if l.gamepadRefs[key] > 0 {
		l.gamepadRefs[key]++
		return nil
	}
	if err := l.gamepadDeviceDownLocked(key); err != nil {
		return err
	}
	l.gamepadRefs[key] = 1
	return nil
}

func (l *InputManager) gamepadUpLocked(key gamepadKey) error {
	count := l.gamepadRefs[key]
	if count == 0 {
		return nil
	}
	if count > 1 {
		l.gamepadRefs[key] = count - 1
		return nil
	}
	if err := l.gamepadDeviceUpLocked(key); err != nil {
		return err
	}
	delete(l.gamepadRefs, key)
	return nil
}

func (l *InputManager) gamepadDeviceDownLocked(key gamepadKey) error {
	if key.player > 0 {
		if l.PlayerGamepad == nil {
			return fmt.Errorf("player %d: %w", key.player, platforms.ErrPlayerInputUnsupported)
		}
		if err := l.PlayerGamepad.ButtonDown(key.player, key.code); err != nil {
			return fmt.Errorf("player %d button down %d: %w", key.player, key.code, err)
		}
		return nil
	}
	if l.gpd == nil {
		return l.gamepadUnavailable()
	}
	if err := l.gpd.ButtonDown(key.code); err != nil {
		return fmt.Errorf("button down %d: %w", key.code, err)
	}
	return nil
}

func (l *InputManager) gamepadDeviceUpLocked(key gamepadKey) error {
	if key.player > 0 {
		if l.PlayerGamepad == nil {
			return fmt.Errorf("player %d: %w", key.player, platforms.ErrPlayerInputUnsupported)
		}
		if err := l.PlayerGamepad.ButtonUp(key.player, key.code); err != nil {
			return fmt.Errorf("player %d button up %d: %w", key.player, key.code, err)
		}
		return nil
	}
	if l.gpd == nil {
		return l.gamepadUnavailable()
	}
	if err := l.gpd.ButtonUp(key.code); err != nil {
		return fmt.Errorf("button up %d: %w", key.code, err)
	}
	return nil
}

func (l *InputManager) sessionKeyboardDownLocked(session *inputSession, codes []int) error {
	if session.closed {
		return errors.New("input session is closed")
	}
	state := l.sessionStateLocked(session)
	id := keyboardHoldID(codes)
	if _, ok := state.keyboardHolds[id]; ok {
		return nil
	}
	if len(state.keyboardHolds) >= maxSessionKeyboardHolds {
		return fmt.Errorf("%w: session already holds %d", ErrTooManyKeyboardHolds, maxSessionKeyboardHolds)
	}
	for i, code := range codes {
		if state.keyboard[code] == 0 {
			if err := l.keyboardDownLocked(code); err != nil {
				for j := i - 1; j >= 0; j-- {
					err = errors.Join(err, l.sessionKeyboardCodeUpLocked(state, codes[j]))
				}
				l.removeEmptySessionStateLocked(session, state)
				return err
			}
		}
		state.keyboard[code]++
	}
	state.keyboardHolds[id] = codes
	return nil
}

func (l *InputManager) sessionKeyboardUpLocked(session *inputSession, codes []int) error {
	if session.closed {
		return errors.New("input session is closed")
	}
	state, ok := l.inputSessions[session]
	if !ok {
		return nil
	}
	id := keyboardHoldID(codes)
	held, ok := state.keyboardHolds[id]
	if !ok {
		return nil
	}
	delete(state.keyboardHolds, id)
	var upErr error
	for i := len(held) - 1; i >= 0; i-- {
		upErr = errors.Join(upErr, l.sessionKeyboardCodeUpLocked(state, held[i]))
	}
	l.removeEmptySessionStateLocked(session, state)
	return upErr
}

// sessionKeyboardCodeUpLocked drops one of the session's claims on a key and
// releases the key with the last one. A key that fails to release stays
// claimed, so releasing the session tries it again.
func (l *InputManager) sessionKeyboardCodeUpLocked(state *heldInputState, code int) error {
	count := state.keyboard[code]
	if count == 0 {
		return nil
	}
	if count > 1 {
		state.keyboard[code] = count - 1
		return nil
	}
	if err := l.keyboardUpLocked(code); err != nil {
		return err
	}
	delete(state.keyboard, code)
	return nil
}

func (l *InputManager) sessionGamepadDownLocked(
	session *inputSession,
	target platforms.GamepadTarget,
	code int,
) error {
	if session.closed {
		return errors.New("input session is closed")
	}
	state := l.sessionStateLocked(session)
	if _, ok := sessionHeldGamepadKey(state, target, code); ok {
		return nil
	}
	key, pressed, err := l.gamepadTargetDownLocked(target, code)
	if err != nil {
		l.removeEmptySessionStateLocked(session, state)
		return err
	}
	if pressed {
		state.gamepad[key] = struct{}{}
		if target == platforms.GamepadAuto {
			state.autoGamepad[code] = key
		}
	} else {
		l.removeEmptySessionStateLocked(session, state)
	}
	return nil
}

func (l *InputManager) sessionGamepadUpLocked(
	session *inputSession,
	target platforms.GamepadTarget,
	code int,
) error {
	if session.closed {
		return errors.New("input session is closed")
	}
	state, ok := l.inputSessions[session]
	if !ok {
		return nil
	}
	key, ok := sessionHeldGamepadKey(state, target, code)
	if !ok {
		return nil
	}
	if err := l.gamepadUpLocked(key); err != nil {
		return err
	}
	delete(state.gamepad, key)
	if auto, ok := state.autoGamepad[code]; ok && auto == key {
		delete(state.autoGamepad, code)
	}
	l.removeEmptySessionStateLocked(session, state)
	return nil
}

// sessionHeldGamepadKey finds the press a session holds that a press or
// release for target refers to. An automatic one first looks for the target
// its own automatic press went to.
func sessionHeldGamepadKey(state *heldInputState, target platforms.GamepadTarget, code int) (gamepadKey, bool) {
	if target == platforms.GamepadAuto {
		if key, ok := state.autoGamepad[code]; ok {
			if _, held := state.gamepad[key]; held {
				return key, true
			}
		}
	}
	return heldGamepadKey(state.gamepad, target, code)
}

func (l *InputManager) removeEmptySessionStateLocked(session *inputSession, state *heldInputState) {
	if len(state.keyboard) == 0 && len(state.gamepad) == 0 {
		delete(l.inputSessions, session)
	}
}

func (l *InputManager) releaseInputSessionLocked(session *inputSession) error {
	state, ok := l.inputSessions[session]
	if !ok {
		return nil
	}

	var cleanupErr error
	clear(state.keyboardHolds)
	for code := range state.keyboard {
		if err := l.keyboardUpLocked(code); err != nil {
			cleanupErr = errors.Join(cleanupErr, err)
			continue
		}
		delete(state.keyboard, code)
	}
	for key := range state.gamepad {
		if err := l.gamepadUpLocked(key); err != nil {
			cleanupErr = errors.Join(cleanupErr, err)
			continue
		}
		delete(state.gamepad, key)
	}
	if len(state.gamepad) == 0 {
		clear(state.autoGamepad)
	}
	l.removeEmptySessionStateLocked(session, state)
	return cleanupErr
}

func (l *InputManager) releaseInputSession(session *inputSession) error {
	l.inputMu.Lock()
	defer l.inputMu.Unlock()
	return l.releaseInputSessionLocked(session)
}

func (l *InputManager) keyboardLocalDown(held map[int]int, code int) error {
	l.inputMu.Lock()
	defer l.inputMu.Unlock()
	return l.keyboardLocalDownLocked(held, code)
}

func (l *InputManager) keyboardLocalUp(held map[int]int, code int) error {
	l.inputMu.Lock()
	defer l.inputMu.Unlock()
	return l.keyboardLocalUpLocked(held, code)
}

func (l *InputManager) gamepadLocalDown(
	held map[gamepadKey]int,
	target platforms.GamepadTarget,
	code int,
) (gamepadKey, bool, error) {
	l.inputMu.Lock()
	defer l.inputMu.Unlock()
	return l.gamepadLocalDownLocked(held, target, code)
}

func (l *InputManager) gamepadLocalUp(held map[gamepadKey]int, key gamepadKey) error {
	l.inputMu.Lock()
	defer l.inputMu.Unlock()
	return l.gamepadLocalUpLocked(held, key)
}

func (l *InputManager) releaseKeyboardLocals(held map[int]int) error {
	l.inputMu.Lock()
	defer l.inputMu.Unlock()
	return l.releaseKeyboardLocalsLocked(held)
}

func (l *InputManager) releaseGamepadLocals(held map[gamepadKey]int) error {
	l.inputMu.Lock()
	defer l.inputMu.Unlock()
	return l.releaseGamepadLocalsLocked(held)
}

func (l *InputManager) sessionKeyboardDown(session *inputSession, codes []int) error {
	l.inputMu.Lock()
	defer l.inputMu.Unlock()
	return l.sessionKeyboardDownLocked(session, codes)
}

func (l *InputManager) sessionKeyboardUp(session *inputSession, codes []int) error {
	l.inputMu.Lock()
	defer l.inputMu.Unlock()
	return l.sessionKeyboardUpLocked(session, codes)
}

func (l *InputManager) sessionGamepadDown(session *inputSession, target platforms.GamepadTarget, code int) error {
	l.inputMu.Lock()
	defer l.inputMu.Unlock()
	return l.sessionGamepadDownLocked(session, target, code)
}

func (l *InputManager) sessionGamepadUp(session *inputSession, target platforms.GamepadTarget, code int) error {
	l.inputMu.Lock()
	defer l.inputMu.Unlock()
	return l.sessionGamepadUpLocked(session, target, code)
}

func (l *InputManager) keyboardDeviceEnabled() bool {
	l.inputMu.Lock()
	defer l.inputMu.Unlock()
	return l.kbd != nil
}

func (l *InputManager) gamepadDeviceEnabled() bool {
	l.inputMu.Lock()
	defer l.inputMu.Unlock()
	return l.gpd != nil
}

func (l *InputManager) keyboardLocalDownLocked(held map[int]int, code int) error {
	if err := l.keyboardDownLocked(code); err != nil {
		return err
	}
	held[code]++
	return nil
}

func (l *InputManager) keyboardLocalUpLocked(held map[int]int, code int) error {
	if held[code] == 0 {
		return nil
	}
	if err := l.keyboardUpLocked(code); err != nil {
		return err
	}
	if held[code] == 1 {
		delete(held, code)
	} else {
		held[code]--
	}
	return nil
}

// gamepadLocalDownLocked presses code on target for the length of one
// request. pressed is false when nothing was pressed, so there is nothing to
// release.
func (l *InputManager) gamepadLocalDownLocked(
	held map[gamepadKey]int,
	target platforms.GamepadTarget,
	code int,
) (key gamepadKey, pressed bool, err error) {
	key, pressed, err = l.gamepadTargetDownLocked(target, code)
	if err != nil || !pressed {
		return gamepadKey{}, false, err
	}
	held[key]++
	return key, true, nil
}

func (l *InputManager) gamepadLocalUpLocked(held map[gamepadKey]int, key gamepadKey) error {
	if held[key] == 0 {
		return nil
	}
	if err := l.gamepadUpLocked(key); err != nil {
		return err
	}
	if held[key] == 1 {
		delete(held, key)
	} else {
		held[key]--
	}
	return nil
}

func (l *InputManager) releaseKeyboardLocalsLocked(held map[int]int) error {
	var cleanupErr error
	for code, count := range held {
		for range count {
			if err := l.keyboardUpLocked(code); err != nil {
				cleanupErr = errors.Join(cleanupErr, err)
				break
			}
		}
	}
	return cleanupErr
}

func (l *InputManager) releaseGamepadLocalsLocked(held map[gamepadKey]int) error {
	var cleanupErr error
	for key, count := range held {
		for range count {
			if err := l.gamepadUpLocked(key); err != nil {
				cleanupErr = errors.Join(cleanupErr, err)
				break
			}
		}
	}
	return cleanupErr
}

func (l *InputManager) pressKeyboardToken(arg string) (retErr error) {
	codes, isCombo, err := keyboardmap.ParseKeyCombo(arg)
	if err != nil {
		return fmt.Errorf("failed to parse key combo: %w", err)
	}
	codes = keyboardmap.ExpandShift(codes)
	isCombo = isCombo || len(codes) > 1

	l.sequenceMu.Lock()
	defer l.sequenceMu.Unlock()
	if !l.keyboardDeviceEnabled() {
		return errors.New("virtual keyboard is disabled")
	}

	held := make(map[int]int)
	var pressErr error
	defer func() {
		retErr = errors.Join(retErr, l.releaseKeyboardLocals(held))
	}()
	for _, code := range codes {
		if err := l.keyboardLocalDown(held, code); err != nil {
			pressErr = err
			break
		}
	}
	if pressErr == nil {
		pressErr = sleepInputContext(context.Background(), l.keyboardDelay)
	}
	if pressErr == nil {
		for i := len(codes) - 1; i >= 0; i-- {
			if err := l.keyboardLocalUp(held, codes[i]); err != nil {
				pressErr = err
				break
			}
		}
	}
	if pressErr != nil {
		if isCombo {
			return fmt.Errorf("failed to press keyboard combo: %w", pressErr)
		}
		return fmt.Errorf("failed to press keyboard key: %w", pressErr)
	}
	return nil
}

func (l *InputManager) pressGamepadToken(name string) (retErr error) {
	l.sequenceMu.Lock()
	defer l.sequenceMu.Unlock()
	if err := l.gamepadTargetReady(platforms.GamepadAuto); err != nil {
		return err
	}
	code, ok := gamepadmap.ToGamepadCode(name)
	if !ok {
		return fmt.Errorf("unknown button: %s", name)
	}

	held := make(map[gamepadKey]int)
	defer func() {
		retErr = errors.Join(retErr, l.releaseGamepadLocals(held))
	}()
	key, pressed, err := l.gamepadLocalDown(held, platforms.GamepadAuto, code)
	if err != nil {
		return fmt.Errorf("failed to press gamepad button %s: %w", name, err)
	}
	if !pressed {
		return nil
	}
	if err := sleepInputContext(context.Background(), l.gamepadDelay); err != nil {
		return fmt.Errorf("failed to press gamepad button %s: %w", name, err)
	}
	if err := l.gamepadLocalUp(held, key); err != nil {
		return fmt.Errorf("failed to press gamepad button %s: %w", name, err)
	}
	return nil
}

func (l *InputManager) pressKeyboardSequence(args []string, interKeyDelay time.Duration) error {
	l.sequenceMu.Lock()
	defer l.sequenceMu.Unlock()
	return l.keyboardPressSequenceLocked(context.Background(), args, interKeyDelay, nil)
}

func (l *InputManager) pressGamepadSequence(
	target platforms.GamepadTarget,
	args []string,
	interKeyDelay time.Duration,
) error {
	l.sequenceMu.Lock()
	defer l.sequenceMu.Unlock()
	return l.gamepadPressSequenceLocked(context.Background(), target, args, interKeyDelay, nil)
}

func (l *InputManager) keyboardPressSequenceLocked(
	ctx context.Context,
	args []string,
	interKeyDelay time.Duration,
	session *inputSession,
) (retErr error) {
	if !l.keyboardDeviceEnabled() {
		return errors.New("virtual keyboard is disabled")
	}
	if interKeyDelay == 0 {
		interKeyDelay = DefaultInterKeyDelay
	}

	const shiftCode = keyboardmap.LeftShiftCode
	localHeld := make(map[int]int)
	defer func() {
		retErr = errors.Join(retErr, l.releaseKeyboardLocals(localHeld))
	}()

	localDown := func(code int) error {
		return l.keyboardLocalDown(localHeld, code)
	}
	localUp := func(code int) error {
		return l.keyboardLocalUp(localHeld, code)
	}
	localDownAll := func(codes []int) error {
		for _, code := range codes {
			if err := localDown(code); err != nil {
				return err
			}
		}
		return nil
	}
	localUpAll := func(codes []int) error {
		for i := len(codes) - 1; i >= 0; i-- {
			if err := localUp(codes[i]); err != nil {
				return err
			}
		}
		return nil
	}
	persistentDown := func(codes []int) error {
		if session == nil {
			return localDownAll(codes)
		}
		return l.sessionKeyboardDown(session, codes)
	}
	persistentUp := func(codes []int) error {
		if session == nil {
			return localUpAll(codes)
		}
		return l.sessionKeyboardUp(session, codes)
	}

	for i := 0; i < len(args); {
		if err := ctx.Err(); err != nil {
			return err
		}
		token := args[i]
		if macro, ok := parseInputMacroToken(token); ok {
			switch macro.action {
			case inputMacroNone:
				return fmt.Errorf("unsupported input macro token %q", token)
			case inputMacroDelay:
				duration, err := parseBoundedInputMacroDuration(macro.duration)
				if err != nil {
					return fmt.Errorf("invalid delay token %q: %w", token, err)
				}
				if err := sleepInputContext(ctx, duration); err != nil {
					return fmt.Errorf("delay token %q: %w", token, err)
				}
			case inputMacroPress, inputMacroRelease, inputMacroHold:
				codes, err := resolveHoldKeyCodes(macro.name)
				if err != nil {
					return fmt.Errorf("token %q: %w", token, err)
				}
				switch macro.action {
				case inputMacroNone, inputMacroDelay:
					return fmt.Errorf("unsupported input macro token %q", token)
				case inputMacroPress:
					if downErr := persistentDown(codes); downErr != nil {
						return fmt.Errorf("token %q: %w", token, downErr)
					}
				case inputMacroRelease:
					if upErr := persistentUp(codes); upErr != nil {
						return fmt.Errorf("token %q: %w", token, upErr)
					}
				case inputMacroHold:
					holdDuration := l.keyboardDelay
					if macro.duration != "" {
						holdDuration, err = parseBoundedInputMacroDuration(macro.duration)
						if err != nil {
							return fmt.Errorf("invalid hold duration in %q: %w", token, err)
						}
					}
					if err := localDownAll(codes); err != nil {
						return fmt.Errorf("token %q key down: %w", token, err)
					}
					if err := sleepInputContext(ctx, holdDuration); err != nil {
						return fmt.Errorf("token %q hold: %w", token, err)
					}
					if err := localUpAll(codes); err != nil {
						return fmt.Errorf("token %q key up: %w", token, err)
					}
				}
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			i++
			continue
		}

		if baseCode, ok := keyboardmap.IsShiftedKey(token); ok {
			end := i + 1
			for end < len(args) {
				if _, shifted := keyboardmap.IsShiftedKey(args[end]); !shifted {
					break
				}
				end++
			}
			if err := localDown(shiftCode); err != nil {
				return fmt.Errorf("failed to press shift down: %w", err)
			}
			for j := i; j < end; j++ {
				if j > i {
					baseCode, _ = keyboardmap.IsShiftedKey(args[j])
				}
				if err := localDown(baseCode); err != nil {
					return fmt.Errorf("failed to press shifted key %q down: %w", args[j], err)
				}
				if err := sleepInputContext(ctx, l.keyboardDelay); err != nil {
					return fmt.Errorf("press shifted key %q: %w", args[j], err)
				}
				if err := localUp(baseCode); err != nil {
					return fmt.Errorf("failed to release shifted key %q: %w", args[j], err)
				}
				if err := sleepInputContext(ctx, interKeyDelay); err != nil {
					return fmt.Errorf("inter-key delay: %w", err)
				}
			}
			if err := localUp(shiftCode); err != nil {
				return fmt.Errorf("failed to release shift: %w", err)
			}
			i = end
			continue
		}

		codes, _, err := keyboardmap.ParseKeyCombo(token)
		if err != nil {
			return fmt.Errorf("failed to parse key %q: %w", token, err)
		}
		codes = keyboardmap.ExpandShift(codes)
		if err := localDownAll(codes); err != nil {
			return fmt.Errorf("failed to press key %q down: %w", token, err)
		}
		if err := sleepInputContext(ctx, l.keyboardDelay); err != nil {
			return fmt.Errorf("press key %q: %w", token, err)
		}
		if err := localUpAll(codes); err != nil {
			return fmt.Errorf("failed to release key %q: %w", token, err)
		}
		if err := sleepInputContext(ctx, interKeyDelay); err != nil {
			return fmt.Errorf("inter-key delay: %w", err)
		}
		i++
	}
	return nil
}

func (l *InputManager) gamepadPressSequenceLocked(
	ctx context.Context,
	target platforms.GamepadTarget,
	args []string,
	interKeyDelay time.Duration,
	session *inputSession,
) (retErr error) {
	if err := l.gamepadTargetReady(target); err != nil {
		return err
	}
	if interKeyDelay == 0 {
		interKeyDelay = DefaultInterKeyDelay
	}

	localHeld := make(map[gamepadKey]int)
	defer func() {
		retErr = errors.Join(retErr, l.releaseGamepadLocals(localHeld))
	}()
	// tap presses code, holds it for hold and releases it. A button the
	// running game has no input for is skipped, keeping the timing.
	tap := func(code int, hold time.Duration) (string, error) {
		key, pressed, err := l.gamepadLocalDown(localHeld, target, code)
		if err != nil {
			return "down", err
		}
		if err := sleepInputContext(ctx, hold); err != nil {
			return "hold", err
		}
		if !pressed {
			return "", nil
		}
		if err := l.gamepadLocalUp(localHeld, key); err != nil {
			return "up", err
		}
		return "", nil
	}
	persistentDown := func(code int) error {
		if session == nil {
			_, _, err := l.gamepadLocalDown(localHeld, target, code)
			return err
		}
		return l.sessionGamepadDown(session, target, code)
	}
	persistentUp := func(code int) error {
		if session == nil {
			l.inputMu.Lock()
			defer l.inputMu.Unlock()
			key, ok := heldGamepadKey(heldKeys(localHeld), target, code)
			if !ok {
				return nil
			}
			return l.gamepadLocalUpLocked(localHeld, key)
		}
		return l.sessionGamepadUp(session, target, code)
	}

	for _, token := range args {
		if err := ctx.Err(); err != nil {
			return err
		}
		if macro, ok := parseInputMacroToken(token); ok {
			switch macro.action {
			case inputMacroNone:
				return fmt.Errorf("unsupported input macro token %q", token)
			case inputMacroDelay:
				duration, err := parseBoundedInputMacroDuration(macro.duration)
				if err != nil {
					return fmt.Errorf("invalid delay token %q: %w", token, err)
				}
				if err := sleepInputContext(ctx, duration); err != nil {
					return fmt.Errorf("delay token %q: %w", token, err)
				}
			case inputMacroPress, inputMacroRelease, inputMacroHold:
				code, err := resolveGamepadHoldCode(macro.name)
				if err != nil {
					return fmt.Errorf("token %q: %w", token, err)
				}
				switch macro.action {
				case inputMacroNone, inputMacroDelay:
					return fmt.Errorf("unsupported input macro token %q", token)
				case inputMacroPress:
					if downErr := persistentDown(code); downErr != nil {
						return fmt.Errorf("token %q: %w", token, downErr)
					}
				case inputMacroRelease:
					if upErr := persistentUp(code); upErr != nil {
						return fmt.Errorf("token %q: %w", token, upErr)
					}
				case inputMacroHold:
					holdDuration := l.gamepadDelay
					if macro.duration != "" {
						holdDuration, err = parseBoundedInputMacroDuration(macro.duration)
						if err != nil {
							return fmt.Errorf("invalid hold duration in %q: %w", token, err)
						}
					}
					if step, err := tap(code, holdDuration); err != nil {
						if step == "hold" {
							return fmt.Errorf("token %q hold: %w", token, err)
						}
						return fmt.Errorf("token %q button %s: %w", token, step, err)
					}
				}
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			continue
		}

		code, ok := gamepadmap.ToGamepadCode(token)
		if !ok {
			return fmt.Errorf("unknown button: %s", token)
		}
		if step, err := tap(code, l.gamepadDelay); err != nil {
			switch step {
			case "down":
				return fmt.Errorf("failed to press gamepad button %s: %w", token, err)
			case "up":
				return fmt.Errorf("failed to release gamepad button %s: %w", token, err)
			default:
				return fmt.Errorf("press gamepad button %s: %w", token, err)
			}
		}
		if err := sleepInputContext(ctx, interKeyDelay); err != nil {
			return fmt.Errorf("inter-button delay: %w", err)
		}
	}
	return nil
}

func (l *InputManager) closeInputDevices() {
	l.inputMu.Lock()
	defer l.inputMu.Unlock()

	for session := range l.inputSessions {
		session.closed = true
		if err := l.releaseInputSessionLocked(session); err != nil {
			log.Warn().Err(err).Msg("error releasing input session during device shutdown")
		}
	}
	for code := range l.keyboardRefs {
		if l.kbd != nil {
			if err := l.kbd.KeyUp(code); err != nil {
				log.Warn().Err(err).Int("key_code", code).Msg("error releasing keyboard key during device shutdown")
			}
		}
		delete(l.keyboardRefs, code)
	}
	for key := range l.gamepadRefs {
		if key.player > 0 || l.gpd != nil {
			if err := l.gamepadDeviceUpLocked(key); err != nil {
				log.Warn().Err(err).Int("button_code", key.code).Int("player", key.player).
					Msg("error releasing gamepad button during device shutdown")
			}
		}
		delete(l.gamepadRefs, key)
	}
	clear(l.inputSessions)

	if l.kbd != nil {
		if err := l.kbd.Close(); err != nil {
			log.Warn().Err(err).Msg("error closing keyboard")
		}
		l.kbd = nil
	}
	if l.gpd != nil {
		if err := l.gpd.Close(); err != nil {
			log.Warn().Err(err).Msg("error closing gamepad")
		}
		l.gpd = nil
	}
}

func heldKeys(held map[gamepadKey]int) map[gamepadKey]struct{} {
	keys := make(map[gamepadKey]struct{}, len(held))
	for key := range held {
		keys[key] = struct{}{}
	}
	return keys
}
