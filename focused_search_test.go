package main

import (
	"strings"
	"testing"
)

func TestFocusedSearchAndNoCommandHints(t *testing.T) {
	c := Config{Mode: "native"}
	for _, p := range []string{"读取 sales.csv，计算总金额，不执行终端。", "读取 invoice.py，不要运行终端。", "修改 job.py，不要用终端。"} {
		h := appWorkflowHint(c, p, nil)
		if strings.Contains(h, "run_program") || strings.Contains(h, "installed programs") || strings.Contains(h, "execute installed") {
			t.Fatalf("contradictory execution hint: %s", h)
		}
	}
	h := appWorkflowHint(c, "找到日志中的匹配记录，读取相邻行，不执行终端。", nil)
	if !strings.Contains(h, "distinctive content directly") || strings.Contains(h, "execute installed") {
		t.Fatal(h)
	}
}
