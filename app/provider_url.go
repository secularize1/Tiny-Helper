package main

import (
	"errors"
	"net"
	"net/url"
	"strings"
)

// Validate independently of endpoint construction so the saved connection and
// its credential identity do not change when a complete operation URL is used.
func validateProviderBase(raw string) (string, *url.URL, error) {
	base := strings.TrimRight(strings.TrimSpace(raw), "/")
	u, err := url.Parse(base)
	if err != nil || u.Hostname() == "" || u.User != nil || u.ForceQuery || u.RawQuery != "" || strings.Contains(base, "#") {
		return "", nil, errors.New("请输入完整 API Base URL（含 http:// 或 https://，不含用户名、密码、查询参数或片段）")
	}
	host := u.Hostname()
	ip := net.ParseIP(host)
	if u.Scheme != "https" && !(u.Scheme == "http" && (host == "localhost" || (ip != nil && ip.IsLoopback()))) {
		return "", nil, errors.New("远程 API 请使用 HTTPS；本机 API 可使用 HTTP")
	}
	path := u.EscapedPath()
	switch {
	case strings.HasSuffix(path, "/responses"):
		return "", nil, errors.New("此连接目前仅支持 Chat Completions 协议，不支持 Responses API；请输入兼容 /chat/completions 的 Base URL")
	case strings.HasSuffix(path, "/messages"):
		return "", nil, errors.New("此连接目前仅支持 Chat Completions 协议，不支持原生 Messages API；请输入服务商提供的 OpenAI 兼容 Base URL")
	case strings.HasSuffix(path, ":generateContent"), strings.HasSuffix(path, ":streamGenerateContent"):
		return "", nil, errors.New("此连接目前仅支持 Chat Completions 协议，不支持原生 Gemini GenerateContent API；请输入 Gemini 的 OpenAI 兼容 Base URL")
	}
	return base, u, nil
}

// Accept a copied Chat Completions or models operation URL without duplicating
// its terminal route. Match literal escaped paths: encoded separators or
// intermediate path components may be meaningful proxy prefixes. Do not guess
// /v1, follow redirects, probe alternative origins, or replay a POST.
func providerEndpoint(raw, route string) (string, error) {
	base, u, err := validateProviderBase(raw)
	if err != nil {
		return "", err
	}
	for _, endpoint := range []string{"/chat/completions", "/models"} {
		if strings.HasSuffix(u.EscapedPath(), endpoint) {
			base = strings.TrimSuffix(base, endpoint)
			break
		}
	}
	return base + route, nil
}
