package main

import "strings"

const recoveryUnknown = "UNKNOWN: interrupted before a durable result; effects may remain. Inspect the workspace before retrying. Do not automatically repeat."
const recoveryNotRun = "NOT RUN: this call was not started before the interruption."

func recoveryLabel(a ToolArgs, key string) string {
	detail := a.Path
	if a.Op == "run" {
		detail = toolDetail(a)
	}
	if key != "" {
		detail = strings.ReplaceAll(detail, key, "[key]")
	}
	detail = strings.Join(strings.Fields(detail), " ")
	return strings.TrimSpace(a.Op + " " + capText(detail, 100))
}

func recoveryStatus(out string) string {
	switch {
	case strings.HasPrefix(out, "OK:"), strings.HasPrefix(out, "Exit 0"):
		return "成功"
	case strings.HasPrefix(out, "DENIED:"):
		return "已拒绝"
	case strings.HasPrefix(out, "ERROR:"):
		return "未成功，可能有部分影响，需核对"
	default:
		return "已获得结果"
	}
}
