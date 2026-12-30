package main

import (
	"strings"
	"testing"
)

func TestSafeProxyInheritanceDoesNotExposeCredentials(t *testing.T) {
	for _, tc := range []struct {
		key, value string
		want       bool
	}{
		{"HTTPS_PROXY", "http://proxy.example:3128", true},
		{"http_proxy", "proxy.example:3128", true},
		{"ALL_PROXY", "socks5h://127.0.0.1:1080", true},
		{"NO_PROXY", "localhost,127.0.0.1,.example.org", true},
		{"HTTPS_PROXY", "http://user:password@proxy.example", false},
		{"HTTP_PROXY", "http://proxy.example/secret-path", false},
		{"HTTP_PROXY", "http://proxy.example?token=private", false},
		{"HTTPS_PROXY", "file:///etc/passwd", false},
		{"HTTPS_PROXY", "http://proxy.example\nSECRET=x", false},
		{"API_KEY", "secret", false},
	} {
		if safeProxyVariable(tc.key, tc.value) != tc.want {
			t.Errorf("proxy policy %s mismatch", tc.key)
		}
	}
	t.Setenv("HTTP_PROXY", "http://proxy.example:3128")
	t.Setenv("HTTPS_PROXY", "http://user:password@proxy.example")
	t.Setenv("NO_PROXY", "localhost,.example.org")
	t.Setenv("TINY_PRIVATE_KEY", "never-inherit")
	out := strings.Join(minimalEnv(), "\n")
	if !strings.Contains(out, "HTTP_PROXY=http://proxy.example:3128") || !strings.Contains(out, "NO_PROXY=localhost,.example.org") || strings.Contains(out, "user:password") || strings.Contains(out, "never-inherit") {
		t.Fatal("safe proxy environment policy broken")
	}
}
func TestAgentPromptIncludesLocalShell(t *testing.T) {
	for _, mode := range []string{"native", "text"} {
		if !strings.Contains(promptFor(Config{Mode: mode}), "Local shell:") {
			t.Fatal("missing shell hint")
		}
	}
	if strings.Contains(promptFor(Config{Mode: "chat"}), "Local shell:") {
		t.Fatal("chat has unnecessary shell context")
	}
}
