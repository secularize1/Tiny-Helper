package main

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const updateAttempts = 4
const metadataAttempts = 3
const updateAttemptTimeout = 55 * time.Second
const metadataAttemptTimeout = 6 * time.Second
const updateTotalTimeout = 4 * time.Minute
const metadataFreshness = 5 * time.Minute

type updaterError struct {
	code, message string
	retryable     bool
	retryAfter    time.Duration
}

func (e *updaterError) Error() string              { return e.message }
func updateProblem(code, msg string) *updaterError { return &updaterError{code: code, message: msg} }
func updateErrorInfo(err error) *updaterError {
	if err == nil {
		return nil
	}
	var u *updaterError
	if errors.As(err, &u) {
		return u
	}
	if errors.Is(err, context.Canceled) {
		return updateProblem("cancelled", "更新已取消，当前版本保持不变。")
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return updateProblem("network", "连接 GitHub 超时，请检查网络后重试。")
	}
	return updateProblem("local_io", "更新未完成，当前版本保持不变："+err.Error())
}
func updateNetworkError(err error, outer context.Context) *updaterError {
	if outer.Err() != nil {
		return updateErrorInfo(outer.Err())
	}
	var ue *updaterError
	if errors.As(err, &ue) {
		return ue
	}
	var cert *tls.CertificateVerificationError
	var unknown x509.UnknownAuthorityError
	var invalid x509.CertificateInvalidError
	var host x509.HostnameError
	if errors.As(err, &cert) || errors.As(err, &unknown) || errors.As(err, &invalid) || errors.As(err, &host) {
		return updateProblem("integrity", "GitHub TLS 证书验证失败，已拒绝连接。")
	}
	// Avoid exposing the signed CDN URL, proxy credentials, or transport internals.
	return &updaterError{code: "network", message: "GitHub 网络连接中断或超时，请检查网络后重试。", retryable: true}
}
func updateHTTPError(res *http.Response) *updaterError {
	status := res.StatusCode
	now := time.Now()
	retry := parseRetryAfter(res.Header.Get("Retry-After"), now)
	rate := status == http.StatusTooManyRequests || (status == http.StatusForbidden && (res.Header.Get("X-RateLimit-Remaining") == "0" || res.Header.Get("Retry-After") != ""))
	if rate {
		if retry == 0 && res.Header.Get("X-RateLimit-Remaining") == "0" {
			if n, e := strconv.ParseInt(res.Header.Get("X-RateLimit-Reset"), 10, 64); e == nil && n > now.Unix() {
				retry = time.Unix(n, 0).Sub(now)
			}
		}
		return &updaterError{code: "rate_limited", message: "GitHub 更新接口暂时限流，请稍后重试。", retryable: retry > 0 && retry <= 5*time.Second, retryAfter: retry}
	}
	transient := status == 408 || status == 500 || status == 502 || status == 503 || status == 504
	return &updaterError{code: "http", message: fmt.Sprintf("GitHub 更新请求 HTTP %d，请稍后重试。", status), retryable: transient, retryAfter: retry}
}
func updateDelay(attempt int, err *updaterError) time.Duration {
	if err == nil || !err.retryable {
		return 0
	}
	if err.retryAfter > 5*time.Second {
		return 0
	}
	return max(time.Duration(200*(1<<min(attempt-1, 3)))*time.Millisecond, err.retryAfter)
}
func updateWait(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return nil
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func updateClient() *http.Client {
	// The OS/environment HTTPS proxy setting is honored by Go's standard
	// transport. No model credentials, custom proxy service or TLS bypass.
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.ResponseHeaderTimeout = 15 * time.Second
	return &http.Client{Transport: transport, Timeout: 120 * time.Second, CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) >= 5 || !allowedUpdateURL(req.URL) {
			return updateProblem("integrity", "更新下载重定向不可信")
		}
		// The metadata origin must stay at the pinned official API endpoint;
		// only the pinned versioned EXE or GitHub release CDN can serve bytes.
		if len(via) > 0 && via[0].URL.String() == releaseAPI {
			if req.URL.String() != releaseAPI {
				return updateProblem("integrity", "更新元数据重定向不可信")
			}
		} else if len(via) > 0 {
			host := strings.ToLower(req.URL.Hostname())
			if host == "api.github.com" || (host == "github.com" && req.URL.String() != via[0].URL.String()) {
				return updateProblem("integrity", "更新下载重定向不可信")
			}
		}
		req.Header.Del("Authorization")
		req.Header.Del("Cookie")
		return nil
	}}
}
func updateRequest(ctx context.Context, c *http.Client, source string, offset int64, etag string) (*http.Response, error) {
	u, e := url.Parse(source)
	if e != nil || !allowedUpdateURL(u) {
		return nil, updateProblem("integrity", "更新地址不可信")
	}
	req, e := http.NewRequestWithContext(ctx, http.MethodGet, source, nil)
	if e != nil {
		return nil, updateProblem("integrity", "更新地址不可信")
	}
	req.Header.Set("User-Agent", "Tiny-Helper/"+version)
	req.Header.Set("Accept-Encoding", "identity")
	if source == releaseAPI {
		req.Header.Set("Accept", "application/vnd.github+json")
	} else {
		req.Header.Set("Accept", "application/octet-stream")
	}
	if offset > 0 {
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-", offset))
		if etag != "" {
			req.Header.Set("If-Range", etag)
		}
	}
	return c.Do(req)
}
func fetchLatestUpdate(ctx context.Context, c *http.Client) (updateInfo, error) {
	return fetchLatestUpdateProgress(ctx, c, nil)
}
func fetchLatestUpdateProgress(ctx context.Context, c *http.Client, report func(updateProgress)) (updateInfo, error) {
	var last *updaterError
	for attempt := 1; attempt <= metadataAttempts; attempt++ {
		if ctx.Err() != nil {
			return updateInfo{}, updateErrorInfo(ctx.Err())
		}
		if report != nil {
			report(updateProgress{Phase: "checking", Attempt: attempt, MaxAttempts: metadataAttempts, Message: "正在获取 GitHub 官方发布信息"})
		}
		attemptCtx, cancel := context.WithTimeout(ctx, metadataAttemptTimeout)
		r, e := updateRequest(attemptCtx, c, releaseAPI, 0, "")
		if e != nil {
			last = updateNetworkError(e, ctx)
		} else if r.StatusCode != 200 {
			last = updateHTTPError(r)
			r.Body.Close()
		} else {
			b, readErr := io.ReadAll(io.LimitReader(r.Body, 1<<20+1))
			r.Body.Close()
			if readErr != nil {
				last = updateNetworkError(readErr, ctx)
			} else if len(b) > 1<<20 {
				cancel()
				return updateInfo{}, updateProblem("integrity", "更新元数据超过安全大小限制")
			} else {
				var release githubRelease
				if e = json.Unmarshal(b, &release); e != nil {
					cancel()
					return updateInfo{}, updateProblem("integrity", "GitHub 更新元数据无效")
				}
				u, e := releaseInfo(release, version)
				cancel()
				if e != nil {
					return updateInfo{}, updateProblem("integrity", e.Error())
				}
				return u, nil
			}
		}
		cancel()
		delay := updateDelay(attempt, last)
		if attempt == metadataAttempts || delay == 0 {
			return updateInfo{}, last
		}
		if report != nil {
			report(updateProgress{Phase: "retrying", Attempt: attempt, MaxAttempts: metadataAttempts, RetryInMS: delay.Milliseconds(), Message: last.Error()})
		}
		if e = updateWait(ctx, delay); e != nil {
			return updateInfo{}, updateErrorInfo(e)
		}
	}
	return updateInfo{}, last
}
func strongETag(v string) string {
	v = strings.TrimSpace(v)
	if len(v) < 2 || len(v) > 512 || v[0] != '"' || v[len(v)-1] != '"' || strings.ContainsAny(v[1:len(v)-1], "\r\n\x00\"") {
		return ""
	}
	return v
}
func exactContentRange(value string, start, total int64) bool {
	return value == fmt.Sprintf("bytes %d-%d/%d", start, total-1, total)
}
func invalidAssetBody(r *http.Response) bool {
	ct := strings.ToLower(r.Header.Get("Content-Type"))
	encoding := strings.ToLower(strings.TrimSpace(r.Header.Get("Content-Encoding")))
	return strings.Contains(ct, "text/html") || strings.Contains(ct, "application/json") || (encoding != "" && encoding != "identity")
}

type updateWriter struct {
	file     *os.File
	received *int64
	report   func(int64)
	err      error
}

func (w *updateWriter) Write(p []byte) (int, error) {
	n, e := w.file.Write(p)
	*w.received += int64(n)
	if e != nil {
		w.err = e
	}
	if w.report != nil {
		w.report(*w.received)
	}
	return n, e
}
func stageUpdate(ctx context.Context, c *http.Client, target string, u updateInfo) (string, error) {
	return stageUpdateProgress(ctx, c, target, u, nil)
}
func stageUpdateProgress(ctx context.Context, c *http.Client, target string, u updateInfo, report func(updateProgress)) (name string, err error) {
	if _, ok := versionParts(u.Latest); !ok || !u.Available || u.Size < 1024 || u.Size > maxUpdateBytes || len(u.SHA256) != 64 || strings.ToLower(u.SHA256) != u.SHA256 {
		return "", updateProblem("integrity", "更新信息无效")
	}
	if _, e := hex.DecodeString(u.SHA256); e != nil {
		return "", updateProblem("integrity", "更新校验信息无效")
	}
	if ctx.Err() != nil {
		return "", updateErrorInfo(ctx.Err())
	}
	f, e := os.CreateTemp(filepath.Dir(target), ".tinyhelper-update-*.tmp")
	if e != nil {
		return "", updateProblem("local_io", "无法写入当前 EXE 所在目录，请检查磁盘空间和权限。")
	}
	stage := f.Name()
	defer func() {
		_ = f.Close()
		if err != nil {
			_ = os.Remove(stage)
		}
	}()
	var offset int64
	var etag string
	var usedResume bool
	var last *updaterError
	reset := func() error {
		if e := f.Truncate(0); e != nil {
			return e
		}
		if _, e := f.Seek(0, io.SeekStart); e != nil {
			return e
		}
		offset = 0
		etag = ""
		usedResume = false
		return nil
	}
	for attempt := 1; attempt <= updateAttempts; attempt++ {
		if ctx.Err() != nil {
			return "", updateErrorInfo(ctx.Err())
		}
		resuming := offset > 0
		state := updateProgress{Phase: "downloading", Attempt: attempt, MaxAttempts: updateAttempts, Received: offset, Total: u.Size, Resuming: resuming, Message: "正在从 GitHub 官方发布下载"}
		if report != nil {
			report(state)
		}
		attemptCtx, cancel := context.WithTimeout(ctx, updateAttemptTimeout)
		r, e := updateRequest(attemptCtx, c, assetURL(u.Latest), offset, etag)
		if e != nil {
			last = updateNetworkError(e, ctx)
		} else {
			switch {
			case r.StatusCode == http.StatusRequestedRangeNotSatisfiable && resuming:
				if e = reset(); e != nil {
					r.Body.Close()
					cancel()
					return "", updateProblem("local_io", "无法重置临时更新文件，请检查磁盘空间。")
				}
				last = &updaterError{code: "network", message: "服务不支持本次断点续传，重新完整下载。", retryable: true}
			case r.StatusCode != http.StatusOK && r.StatusCode != http.StatusPartialContent:
				last = updateHTTPError(r)
			case invalidAssetBody(r):
				r.Body.Close()
				cancel()
				return "", updateProblem("integrity", "更新地址返回网页或非预期编码，已拒绝下载。")
			case r.StatusCode == http.StatusPartialContent && (!resuming || !exactContentRange(r.Header.Get("Content-Range"), offset, u.Size) || (r.ContentLength >= 0 && r.ContentLength != u.Size-offset) || (etag != "" && strongETag(r.Header.Get("ETag")) != etag)):
				if !resuming {
					r.Body.Close()
					cancel()
					return "", updateProblem("integrity", "更新服务器返回非预期的部分文件。")
				}
				if e = reset(); e != nil {
					r.Body.Close()
					cancel()
					return "", updateProblem("local_io", "无法重置临时更新文件，请检查磁盘空间。")
				}
				last = &updaterError{code: "integrity", message: "续传范围或文件标识已变化，将重新完整下载。", retryable: true}
			default:
				// A 200 after Range (ignored Range or failed If-Range) is a fresh file,
				// never append it. With no strong ETag the final exact SHA256 is the
				// immutable identity check; partial bytes are never executable.
				if r.StatusCode == 200 {
					if resuming {
						if e = reset(); e != nil {
							r.Body.Close()
							cancel()
							return "", updateProblem("local_io", "无法重置临时更新文件，请检查磁盘空间。")
						}
						state.Received = 0
						state.Resuming = false
						if report != nil {
							report(state)
						}
					}
					if r.ContentLength >= 0 && r.ContentLength != u.Size {
						r.Body.Close()
						cancel()
						return "", updateProblem("integrity", "更新下载大小与官方发布不符")
					}
					etag = strongETag(r.Header.Get("ETag"))
				} else {
					usedResume = true
				}
				lastReported := time.Time{}
				writer := &updateWriter{file: f, received: &offset, report: func(n int64) {
					if report != nil && (n >= u.Size || time.Since(lastReported) >= 100*time.Millisecond) {
						state.Received = min(n, u.Size)
						report(state)
						lastReported = time.Now()
					}
				}}
				_, readErr := io.Copy(writer, io.LimitReader(r.Body, u.Size-offset+1))
				if writer.err != nil {
					r.Body.Close()
					cancel()
					return "", updateProblem("local_io", "写入更新临时文件失败，请检查磁盘空间和权限。")
				}
				if offset > u.Size {
					r.Body.Close()
					cancel()
					return "", updateProblem("integrity", "更新下载超过官方发布大小")
				}
				if offset == u.Size {
					r.Body.Close()
					cancel()
					if ctx.Err() != nil {
						return "", updateErrorInfo(ctx.Err())
					}
					state.Phase = "verifying"
					state.Received = offset
					state.Message = "正在校验官方 SHA256 和 Windows EXE"
					if report != nil {
						report(state)
					}
					if e = f.Sync(); e != nil {
						return "", updateProblem("local_io", "无法保存更新临时文件，请检查磁盘空间。")
					}
					if e = validateDownloadedUpdate(stage, u); e == nil {
						if ctx.Err() != nil {
							return "", updateErrorInfo(ctx.Err())
						}
						if e = f.Close(); e != nil {
							return "", updateProblem("local_io", "无法关闭更新临时文件。")
						}
						return stage, nil
					}
					if usedResume && attempt < updateAttempts {
						if e = reset(); e != nil {
							return "", updateProblem("local_io", "无法重置临时更新文件。")
						}
						last = &updaterError{code: "integrity", message: "续传文件未通过完整校验，将尝试重新完整下载。", retryable: true}
					} else {
						return "", updateProblem("integrity", e.Error())
					}
					goto retry
				}
				if readErr == nil {
					readErr = io.ErrUnexpectedEOF
				}
				last = updateNetworkError(readErr, ctx)
			}
			r.Body.Close()
		}
		cancel()
	retry:
		if ctx.Err() != nil {
			return "", updateErrorInfo(ctx.Err())
		}
		delay := updateDelay(attempt, last)
		if attempt == updateAttempts || delay == 0 {
			return "", last
		}
		if report != nil {
			report(updateProgress{Phase: "retrying", Received: offset, Total: u.Size, Attempt: attempt, MaxAttempts: updateAttempts, Resuming: offset > 0, RetryInMS: delay.Milliseconds(), Message: last.Error()})
		}
		if e = updateWait(ctx, delay); e != nil {
			return "", updateErrorInfo(e)
		}
	}
	return "", last
}
