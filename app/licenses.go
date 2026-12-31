package main

import (
	"fmt"
	"io/fs"
	"strings"

	"tinyhelper"
)

// Keep the root license and notices as the single source of truth.
var licenseFiles = tinyhelper.NoticeFiles()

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
