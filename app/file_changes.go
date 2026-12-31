package main

import (
	"fmt"
	"strings"
)

type FileChange struct {
	UndoID    string `json:"undoID,omitempty"`
	Created   bool   `json:"created,omitempty"`
	Exact     bool   `json:"exact"`
	Added     int    `json:"added"`
	Removed   int    `json:"removed"`
	Truncated bool   `json:"truncated,omitempty"`
}
type diffLine struct {
	kind byte
	text string
}

func splitDiffLines(s string) []string {
	if s == "" {
		return nil
	}
	lines := strings.SplitAfter(s, "\n")
	if lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	return lines
}

// Bounded Myers shortest edit script. Typical code patches have low edit
// distance even when far apart in the file. Expensive rewrites fall back to
// a clearly marked partial preview, never fabricated exact totals.
func boundedDiff(old, new []string) ([]diffLine, bool) {
	n, m := len(old), len(new)
	if n+m > 40000 {
		return nil, false
	}
	const maxD = 256
	limit := min(n+m, maxD)
	offset := limit + 1
	v := make([]int, 2*limit+3)
	trace := make([][]int, 0, limit+1)
	steps := 0
	for d := 0; d <= limit; d++ {
		trace = append(trace, append([]int(nil), v...))
		for k := -d; k <= d; k += 2 {
			x := 0
			if k == -d || (k != d && v[offset+k-1] < v[offset+k+1]) {
				x = v[offset+k+1]
			} else {
				x = v[offset+k-1] + 1
			}
			y := x - k
			for x < n && y < m && old[x] == new[y] {
				x++
				y++
				steps++
				if steps > 500000 {
					return nil, false
				}
			}
			v[offset+k] = x
			if x >= n && y >= m {
				x, y = n, m
				var result []diffLine
				for dist := d; dist >= 0; dist-- {
					prev := trace[dist]
					k = x - y
					pk := k - 1
					if k == -dist || (k != dist && prev[offset+k-1] < prev[offset+k+1]) {
						pk = k + 1
					}
					px := prev[offset+pk]
					py := px - pk
					for x > px && y > py {
						result = append(result, diffLine{' ', old[x-1]})
						x--
						y--
					}
					if dist > 0 {
						if x == px {
							result = append(result, diffLine{'+', new[y-1]})
							y--
						} else {
							result = append(result, diffLine{'-', old[x-1]})
							x--
						}
					}
				}
				for i, j := 0, len(result)-1; i < j; i, j = i+1, j-1 {
					result[i], result[j] = result[j], result[i]
				}
				return result, true
			}
		}
	}
	return nil, false
}

func diffDisplayLine(line string) (string, bool) {
	s := strings.TrimSuffix(line, "\n")
	if strings.HasSuffix(s, "\r") {
		s = strings.TrimSuffix(s, "\r") + " [CRLF]"
	} else if !strings.HasSuffix(line, "\n") {
		s += " [无末尾换行]"
	}
	r := []rune(s)
	if len(r) > 500 {
		return string(r[:500]) + " … [行过长，已截断]", true
	}
	return s, false
}

func describeChange(old, new string, created bool) (FileChange, string) {
	c := FileChange{Created: created}
	a, b := splitDiffLines(old), splitDiffLines(new)
	first := 0
	for first < len(a) && first < len(b) && a[first] == b[first] {
		first++
	}
	ae, be := len(a), len(b)
	for ae > first && be > first && a[ae-1] == b[be-1] {
		ae--
		be--
	}
	var out strings.Builder
	writeLine := func(kind byte, line string) bool {
		shown, cut := diffDisplayLine(line)
		if out.Len()+len(shown) > 14000 {
			c.Truncated = true
			return false
		}
		if cut {
			c.Truncated = true
		}
		fmt.Fprintf(&out, "%c %s\n", kind, shown)
		return true
	}
	if first == ae || first == be {
		c.Exact = true
		c.Added = be - first
		c.Removed = ae - first
		fmt.Fprintf(&out, "@@ 原第 %d 行 / 新第 %d 行 @@\n", first+1, first+1)
		if c.Added == 0 && c.Removed == 0 {
			out.WriteString("无文本行变更\n")
		}
		for _, line := range a[first:ae] {
			if !writeLine('-', line) {
				break
			}
		}
		for _, line := range b[first:be] {
			if !writeLine('+', line) {
				break
			}
		}
		if c.Truncated {
			out.WriteString("… [预览已截断；请核对文件全文]\n")
		}
		return c, out.String()
	}
	diff, ok := boundedDiff(a[first:ae], b[first:be])
	c.Exact = ok
	if !ok {
		c.Truncated = true
		fmt.Fprintf(&out, "@@ 第 %d 行附近 · 大范围改动（仅展示片段，未计算精确增删） @@\n", first+1)
		for _, line := range a[first:min(ae, first+12)] {
			if !writeLine('-', line) {
				break
			}
		}
		for _, line := range b[first:min(be, first+12)] {
			if !writeLine('+', line) {
				break
			}
		}
	} else {
		for _, line := range diff {
			if line.kind == '+' {
				c.Added++
			} else if line.kind == '-' {
				c.Removed++
			}
		}
		oldNext, newNext := first+1, first+1
		inChange := false
		for _, line := range diff {
			if line.kind == ' ' {
				oldNext++
				newNext++
				inChange = false
				continue
			}
			if !inChange {
				if out.Len() > 13800 {
					c.Truncated = true
					break
				}
				fmt.Fprintf(&out, "@@ 原第 %d 行 / 新第 %d 行 @@\n", oldNext, newNext)
				inChange = true
			}
			if !writeLine(line.kind, line.text) {
				break
			}
			if line.kind == '+' {
				newNext++
			} else {
				oldNext++
			}
		}
		if len(diff) == 0 {
			out.WriteString("@@ 无文本行变更 @@\n")
		}
	}
	if c.Truncated {
		out.WriteString("… [预览已截断；请核对文件全文]\n")
	}
	return c, out.String()
}
