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

package models

// Error categories emitted in ErrorData.Category. Clients branch on these
// values, so add new ones rather than renaming existing ones.
const (
	ErrorCategoryBusy            = "busy"
	ErrorCategoryMediaNotFound   = "media_not_found"
	ErrorCategoryDisabled        = "disabled"
	ErrorCategoryInvalidScript   = "invalid_script"
	ErrorCategoryBlocked         = "blocked"
	ErrorCategoryPlaytimeLimit   = "playtime_limit"
	ErrorCategoryCancelled       = "cancelled"
	ErrorCategoryTimeout         = "timeout"
	ErrorCategoryUnavailable     = "unavailable"
	ErrorCategoryExecutionFailed = "execution_failed"
	ErrorCategoryLaunchRepair    = "launch_repair"
	// ErrorCategoryUnsupported means this device cannot do what was asked.
	ErrorCategoryUnsupported = "unsupported"
	// ErrorCategoryNotPermitted means the device could do it but its operating
	// system refuses Core.
	ErrorCategoryNotPermitted = "not_permitted"
	// ErrorCategoryInvalidParams means the request parameters are missing,
	// malformed or fail validation. Validator failures also send the failing
	// rule as Reason and the field as params.field.
	ErrorCategoryInvalidParams = "invalid_params"
	// ErrorCategoryNotFound means a named item other than media does not
	// exist: a deck, client, profile, file, mapping, image or device.
	ErrorCategoryNotFound = "not_found"
	// ErrorCategoryForbidden means the caller is not allowed to do this: its
	// role, the kiosk lock or its origin rules it out.
	ErrorCategoryForbidden = "forbidden"
	// ErrorCategoryConflict means the request no longer matches Core's state,
	// such as a stale cursor or an item that already exists. Retrying from
	// the start can succeed.
	ErrorCategoryConflict = "conflict"
	// ErrorCategoryTooLarge means the request or its payload exceeds a size
	// limit.
	ErrorCategoryTooLarge = "too_large"
	// ErrorCategoryInternal means Core failed for a reason that is not the
	// caller's fault.
	ErrorCategoryInternal = "internal"
)

// Reasons sent with ErrorCategoryForbidden.
const (
	ErrorReasonKioskLocked   = "kiosk_locked"
	ErrorReasonLocalhostOnly = "localhost_only"
	ErrorReasonRole          = "role"
)

// ErrorReasonRestoreInProgress is sent with ErrorCategoryBusy when a backup
// restore holds the device.
const ErrorReasonRestoreInProgress = "restore_in_progress"

// ErrorReasonRestartRequired is sent with ErrorCategoryUnavailable when Core
// must restart before it accepts requests again.
const ErrorReasonRestartRequired = "restart_required"

// ErrorReasonMissingParams is sent with ErrorCategoryInvalidParams when a
// method that needs params received none.
const ErrorReasonMissingParams = "missing_params"

// ErrorData is the structured payload placed in ErrorObject.Data for
// categorized errors. Reason and Params are documented per category and stay
// absent from the JSON for every category that does not define them, so adding
// them changes no existing response shape.
type ErrorData struct {
	Params   map[string]string `json:"params,omitempty"`
	Category string            `json:"category"`
	Reason   string            `json:"reason,omitempty"`
}

// CategorizedError is a client-facing failure with a stable category and a
// message that is safe to send over the API. Error() returns only the safe
// message; the underlying cause is reachable through Unwrap for logging and
// errors.Is, but never reaches the wire because it may contain filesystem
// paths or token contents.
type CategorizedError struct {
	Err      error
	Params   map[string]string
	Category string
	Message  string
	Reason   string
}

func (e *CategorizedError) Error() string {
	return e.Message
}

func (e *CategorizedError) Unwrap() error {
	return e.Err
}

// CategorizedErr wraps err with a stable category and a safe message.
func CategorizedErr(category, message string, err error) error {
	return &CategorizedError{Err: err, Category: category, Message: message}
}

// CategorizedDetailErr wraps err with a stable category, a safe message and the
// structured detail a client needs to write its own wording. Only categories
// that document a reason and parameters populate them; everything else keeps
// using CategorizedErr and sends the category alone.
func CategorizedDetailErr(category, message, reason string, params map[string]string, err error) error {
	return &CategorizedError{
		Err:      err,
		Params:   params,
		Category: category,
		Message:  message,
		Reason:   reason,
	}
}
