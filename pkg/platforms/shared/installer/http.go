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

package installer

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strconv"
	"time"

	"github.com/ZaparooProject/zaparoo-core/v2/pkg/config"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/tlsroots"
	"github.com/ZaparooProject/zaparoo-core/v2/pkg/helpers/useragent"
	"github.com/rs/zerolog/log"
)

type AuthTransport struct {
	Base http.RoundTripper
}

func (t *AuthTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if t.Base == nil {
		t.Base = http.DefaultTransport
	}

	creds := config.LookupAuth(config.GetAuthCfg(), req.URL.String())
	if creds != nil {
		if creds.Bearer != "" {
			req.Header.Set("Authorization", "Bearer "+creds.Bearer)
		} else if creds.Username != "" {
			user := creds.Username
			pass := creds.Password
			auth := base64.StdEncoding.EncodeToString([]byte(user + ":" + pass))
			req.Header.Set("Authorization", "Basic "+auth)
		}
	}

	resp, err := t.Base.RoundTrip(req)
	if err != nil {
		return nil, fmt.Errorf("failed to perform HTTP round trip: %w", err)
	}
	return resp, nil
}

var timeoutTr = &http.Transport{
	DialContext: (&net.Dialer{
		Timeout:   30 * time.Second,
		KeepAlive: 30 * time.Second,
	}).DialContext,
	ResponseHeaderTimeout: 30 * time.Second,
	TLSHandshakeTimeout:   10 * time.Second,
}

var httpClient = &http.Client{
	Transport: useragent.Transport(&AuthTransport{
		Base: timeoutTr,
	}),
}

// ConfigureHTTPTransport applies the process TLS root configuration to the
// installer's custom timeout transport.
func ConfigureHTTPTransport() {
	transport := tlsroots.Transport(timeoutTr)
	httpClient = &http.Client{
		Transport: useragent.Transport(&AuthTransport{
			Base: transport,
		}),
	}
}

// DownloadHTTPFile downloads opts.url over HTTP or HTTPS, resuming a
// matching partial download with a range request.
func DownloadHTTPFile(opts DownloaderArgs) error {
	return fetch(&opts, &httpSource{url: opts.url})
}

type httpSource struct {
	url string
}

func (s *httpSource) open(ctx context.Context, offset int64, v validator) (*opened, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.url, http.NoBody)
	if err != nil {
		return nil, fmt.Errorf("error creating request: %w", err)
	}
	if offset > 0 {
		req.Header.Set("Range", "bytes="+strconv.FormatInt(offset, 10)+"-")
		req.Header.Set("If-Range", v.ifRange())
	}

	resp, err := httpClient.Do(req) //nolint:gosec // G704: URL from installer config
	if err != nil {
		return nil, transient(ctx, fmt.Errorf("error getting url: %w", err))
	}
	if resp == nil {
		return nil, errors.New("received nil response")
	}
	keepBody := false
	defer func() {
		if keepBody {
			return
		}
		if closeErr := resp.Body.Close(); closeErr != nil {
			log.Debug().Err(closeErr).Msg("error closing response body")
		}
	}()

	switch code := resp.StatusCode; {
	case code == http.StatusOK:
		// Either a fresh download, or the file changed since the partial
		// was fetched and If-Range made the server send all of it.
		keepBody = true
		return &opened{body: resp.Body, start: 0, total: resp.ContentLength, v: responseValidator(resp.Header)}, nil
	case code == http.StatusPartialContent:
		if offset == 0 {
			return nil, errors.New("server sent part of a file that was asked for whole")
		}
		cr, rangeErr := parseContentRange(resp.Header.Get("Content-Range"))
		if rangeErr != nil || cr.first != offset {
			return nil, errResumeRejected
		}
		if resp.ContentLength >= 0 && resp.ContentLength != cr.last-cr.first+1 {
			return nil, errResumeRejected
		}
		got := responseValidator(resp.Header)
		if got.ETag != "" && v.ETag != "" && got.ETag != v.ETag {
			return nil, errResumeRejected
		}
		// Without a strong ETag the date is all that ties these bytes to
		// the ones on disk, so it has to be there and be the same.
		if !strongETag(v.ETag) && (got.LastModified == "" || got.LastModified != v.LastModified) {
			return nil, errResumeRejected
		}
		if got.ETag == "" && got.LastModified == "" {
			got = v
		}
		keepBody = true
		return &opened{body: resp.Body, start: cr.first, end: cr.last + 1, total: cr.complete, v: got}, nil
	case code == http.StatusRequestedRangeNotSatisfiable:
		total, rangeErr := parseUnsatisfiedRange(resp.Header.Get("Content-Range"))
		// Many servers send no validator with a 416, and one that honours
		// If-Range answers a changed file with all of it instead, so only a
		// validator naming another version of the file rules the partial out.
		if rangeErr != nil || v.contradictedBy(responseValidator(resp.Header)) {
			return nil, errResumeRejected
		}
		return nil, &rangeNotSatisfiableError{total: total}
	case code == http.StatusRequestTimeout, code == http.StatusTooManyRequests, code >= 500:
		return nil, retryable(fmt.Errorf("invalid status code: %d", code))
	default:
		return nil, fmt.Errorf("invalid status code: %d", code)
	}
}
