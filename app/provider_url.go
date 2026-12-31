package main

import (
	"errors"
	"net"
	"net/url"
	"strings"
)

const (
	protocolChat      = "chat_completions"
	protocolResponses = "responses"
	protocolAnthropic = "anthropic_messages"
)

func effectiveProtocol(raw string) string {
	if raw == "" {
		return protocolChat
	}
	return raw
}
func parseProtocol(raw string) (string, error) {
	p := effectiveProtocol(raw)
	switch p {
	case protocolChat, protocolResponses, protocolAnthropic:
		return p, nil
	}
	return "", errors.New("请选择支持的模型服务协议")
}

// Legacy callers use Chat Completions by default. A copied operation URL
// is accepted only if it matches the explicitly selected protocol.
func validateProviderBase(raw string) (string, *url.URL, error) {
	return validateProviderBaseFor(raw, protocolChat)
}
func validateProviderBaseFor(raw, protocol string) (string, *url.URL, error) {
	p, err := parseProtocol(protocol)
	if err != nil {
		return "", nil, err
	}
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
	case strings.HasSuffix(path, "/chat/completions") && p != protocolChat:
		return "", nil, errors.New("所选协议不是 Chat Completions；请核对 API Base URL")
	case strings.HasSuffix(path, "/responses") && p != protocolResponses:
		return "", nil, errors.New("所选协议不支持 Responses API 操作地址；请选择 Responses 协议或输入正确 Base URL")
	case strings.HasSuffix(path, "/messages") && p != protocolAnthropic:
		return "", nil, errors.New("所选协议不支持原生 Messages API 操作地址；请选择 Anthropic Messages 协议或输入正确 Base URL")
	case strings.HasSuffix(path, ":generateContent"), strings.HasSuffix(path, ":streamGenerateContent"):
		return "", nil, errors.New("所选协议不支持原生 Gemini GenerateContent API；请使用 Gemini 的 OpenAI 兼容 Base URL")
	}
	return base, u, nil
}

func providerEndpoint(raw, route string) (string, error) {
	return providerEndpointFor(raw, route, protocolChat)
}
func providerEndpointFor(raw, route, protocol string) (string, error) {
	p, err := parseProtocol(protocol)
	if err != nil {
		return "", err
	}
	base, u, err := validateProviderBaseFor(raw, p)
	if err != nil {
		return "", err
	}
	operation := "/chat/completions"
	if p == protocolResponses {
		operation = "/responses"
	} else if p == protocolAnthropic {
		operation = "/messages"
	}
	if route != "/models" && route != operation {
		return "", errors.New("请求操作与已选择的协议不匹配")
	}
	for _, e := range []string{operation, "/models"} {
		if strings.HasSuffix(u.EscapedPath(), e) {
			base = strings.TrimSuffix(base, e)
			break
		}
	}
	return base + route, nil
}
