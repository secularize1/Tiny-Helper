package main

import (
	"regexp"
	"runtime"
	"strings"
)

// A section can constrain a candidate only if the user explicitly references
// its heading in an edit clause. This never chooses a mutation: the model
// must still request that candidate. If no unique positive reference exists,
// require the user to approve the precise diff even in auto-edit mode.
func explicitSectionChoice(prompt string, pairs []EditChange) int {
	if len(pairs) < 2 {
		return 0
	}
	clauses := strings.FieldsFunc(strings.ToLower(prompt), func(r rune) bool { return strings.ContainsRune("，。；、,;!?！？\n", r) })
	has := func(s string, cues ...string) bool {
		for _, cue := range cues {
			if strings.Contains(s, cue) {
				return true
			}
		}
		return false
	}
	result := 0
	for i, pair := range pairs {
		var labels []string
		for _, line := range strings.Split(strings.ToLower(pair.Old), "\n") {
			t := strings.TrimSpace(line)
			if strings.HasPrefix(t, "#") {
				label := strings.TrimSpace(strings.TrimLeft(t, "#"))
				if label != "" && len(label) <= 100 {
					labels = append(labels, label)
				}
			} else if strings.HasPrefix(t, "[") && strings.HasSuffix(t, "]") && len(t) > 2 && len(t) <= 102 {
				labels = append(labels, strings.TrimSpace(t[1:len(t)-1]))
			}
		}
		if len(labels) != 1 {
			continue
		}
		label := regexp.QuoteMeta(labels[0])
		// Require an explicit section reference, not merely a shared word.
		ref, err := regexp.Compile(`(?:^|[^a-z0-9_-])` + label + `\s*(?:小节|章节|段落|部分)|(?:section|heading)\s+["']?` + label + `(?:$|[^a-z0-9_-])`)
		if err != nil {
			continue
		}
		for _, clause := range clauses {
			if !ref.MatchString(clause) || !has(clause, "改成", "改为", "修改", "更改", "替换", "change", "replace", "edit", "update", "set ") || has(clause, "不要改", "不修改", "保留", "原样", "unchanged", "keep ", "preserve", "do not", "don't") {
				continue
			}
			if result != 0 && result != i+1 {
				return 0
			}
			result = i + 1
		}
	}
	return result
}

func explicitlyNamedPath(prompt, path string) bool {
	if path == "" || len(path) > 512 {
		return false
	}
	if runtime.GOOS == "windows" {
		prompt, path = strings.ToLower(prompt), strings.ToLower(path)
	}
	re, err := regexp.Compile(`(?:^|[^a-zA-Z0-9_./\\-])` + regexp.QuoteMeta(path) + `(?:$|[^a-zA-Z0-9_./\\-])`)
	return err == nil && re.MatchString(prompt)
}
