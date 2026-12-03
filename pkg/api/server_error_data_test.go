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

package api

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/models/requests"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/api/validation"
	platformids "github.com/ZaparooProject/zaparoo-core/v2/pkg/platforms/ids"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestUncategorizedErrorData(t *testing.T) {
	t.Parallel()

	fieldErr := &validation.Error{Fields: []validation.FieldError{
		{Field: "maxResults", Tag: "max", Param: "500", Message: "maxresults must be at most 500"},
	}}
	tests := map[string]struct {
		err            error
		want           models.ErrorData
		contextFailure bool
	}{
		"client error category": {
			err:  models.ClientErrf(models.ErrorCategoryNotFound, "deck not found"),
			want: models.ErrorData{Category: models.ErrorCategoryNotFound},
		},
		"validation failure": {
			err: models.ClientErrf(models.ErrorCategoryInvalidParams, "invalid params: %w", fieldErr),
			want: models.ErrorData{
				Category: models.ErrorCategoryInvalidParams,
				Reason:   "max",
				Params:   map[string]string{"field": "maxResults", "param": "500"},
			},
		},
		"missing params": {
			err: models.ClientErr(models.ErrorCategoryInvalidParams, validation.ErrMissingParams),
			want: models.ErrorData{
				Category: models.ErrorCategoryInvalidParams,
				Reason:   models.ErrorReasonMissingParams,
			},
		},
		"invalid params": {
			err:  models.ClientErr(models.ErrorCategoryInvalidParams, validation.ErrInvalidParams),
			want: models.ErrorData{Category: models.ErrorCategoryInvalidParams},
		},
		"timeout": {
			err:            fmt.Errorf("query: %w", context.DeadlineExceeded),
			contextFailure: true,
			want:           models.ErrorData{Category: models.ErrorCategoryTimeout},
		},
		"cancelled": {
			err:            context.Canceled,
			contextFailure: true,
			want:           models.ErrorData{Category: models.ErrorCategoryCancelled},
		},
		"anything else is internal": {
			err:  errors.New("disk on fire"),
			want: models.ErrorData{Category: models.ErrorCategoryInternal},
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tt.want, uncategorizedErrorData(tt.err, tt.contextFailure))
		})
	}
}

func TestForbiddenErrorCarriesCategory(t *testing.T) {
	t.Parallel()

	_, rpcErr := handleRequest(NewMethodMap(), requests.RequestEnv{
		PlatformID: platformids.Linux,
	}, models.RequestObject{JSONRPC: "2.0", Method: models.MethodRun})
	require.NotNil(t, rpcErr)
	data, ok := rpcErr.Data.(models.ErrorData)
	require.True(t, ok)
	assert.Equal(t, models.ErrorCategoryForbidden, data.Category)
	assert.Equal(t, models.ErrorReasonRole, data.Reason)
}
