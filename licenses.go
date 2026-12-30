package main

import (
	"embed"
	"fmt"
	"io/fs"
	"strings"
)

// Keep third-party copyright and license notices available in the standalone
// executable, not only in the optional ZIP or repository.
//
//go:embed LICENSE licenses/*.txt
var licenseFiles embed.FS

func licenseBundle() string {
	var b strings.Builder
	own, err := licenseFiles.ReadFile("LICENSE")
	if err != nil {
		return ""
	}
	fmt.Fprintf(&b, "===== Tiny Helper (MIT) =====\n%s\n\n", own)
	entries, err := fs.Glob(licenseFiles, "licenses/*.txt")
	if err != nil {
		return ""
	}
	for _, name := range entries {
		data, err := licenseFiles.ReadFile(name)
		if err != nil {
			return ""
		}
		fmt.Fprintf(&b, "===== %s =====\n%s\n\n", strings.TrimPrefix(name, "licenses/"), data)
	}
	return b.String()
}
