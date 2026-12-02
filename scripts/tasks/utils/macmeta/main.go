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

// Command macmeta renders the macOS app bundle's Info.plist for a release.
package main

import (
	"bytes"
	"flag"
	"fmt"
	"os"
	"strconv"
	"strings"
	"text/template"
	"time"
)

type templateData struct {
	BundleVersion string
	Year          int
}

func main() {
	version := flag.String("version", "", "release version, such as 2.23.0 or 2.23.0-beta.1")
	tmplPath := flag.String("template", "cmd/mac/app/Info.plist.tmpl", "Info.plist template")
	out := flag.String("out", "", "where to write the rendered Info.plist")
	flag.Parse()

	if *version == "" || *out == "" {
		_, _ = fmt.Fprintln(os.Stderr, "Error: -version and -out are required")
		os.Exit(1)
	}

	//nolint:gosec // build tool reading a path given on its own command line
	tmpl, err := os.ReadFile(*tmplPath)
	if err != nil {
		_, _ = fmt.Fprintf(os.Stderr, "Error reading template: %v\n", err)
		os.Exit(1)
	}
	body, err := render(string(tmpl), *version, time.Now().Year())
	if err != nil {
		_, _ = fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}
	//nolint:gosec // Info.plist is world-readable inside the bundle by design
	if err := os.WriteFile(*out, body, 0o644); err != nil {
		_, _ = fmt.Fprintf(os.Stderr, "Error writing %s: %v\n", *out, err)
		os.Exit(1)
	}
}

func render(tmpl, version string, year int) ([]byte, error) {
	t, err := template.New("Info.plist").Option("missingkey=error").Parse(tmpl)
	if err != nil {
		return nil, fmt.Errorf("parsing template: %w", err)
	}
	var b bytes.Buffer
	if err := t.Execute(&b, templateData{BundleVersion: bundleVersion(version), Year: year}); err != nil {
		return nil, fmt.Errorf("rendering template: %w", err)
	}
	return b.Bytes(), nil
}

// bundleVersion turns a release version into the one to three dot-separated
// integers macOS accepts in CFBundleVersion. A prerelease keeps its release
// numbers; a development build such as "abc1234-dev" has none and gets 0.0.0.
func bundleVersion(version string) string {
	v := strings.TrimPrefix(version, "v")
	if i := strings.IndexAny(v, "-+"); i >= 0 {
		v = v[:i]
	}
	parts := strings.Split(v, ".")
	if len(parts) == 0 || len(parts) > 3 {
		return "0.0.0"
	}
	for _, p := range parts {
		if _, err := strconv.ParseUint(p, 10, 32); err != nil {
			return "0.0.0"
		}
	}
	return v
}
