package download

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

const (
	mediaMaxBytes = int64(512 << 20) // 512 MB safety ceiling for a single track
)

// NewMediaHTTPClient builds a client for user/provider-supplied media URLs.
// Direct connections resolve and dial only public IPs and re-check every redirect.
func NewMediaHTTPClient(proxyURL string) *http.Client {
	tr := &http.Transport{
		Proxy:                 nil,
		MaxIdleConns:          16,
		MaxIdleConnsPerHost:   4,
		IdleConnTimeout:       60 * time.Second,
		TLSHandshakeTimeout:   8 * time.Second,
		ResponseHeaderTimeout: 20 * time.Second,
	}
	proxyURL = strings.TrimSpace(proxyURL)
	if proxyURL != "" {
		if pu, err := url.Parse(proxyURL); err == nil {
			// An explicitly configured proxy is trusted admin infrastructure.
			// Literal localhost/private target hosts are still rejected below.
			tr.Proxy = http.ProxyURL(pu)
			tr.DialContext = (&net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}).DialContext
		}
	}
	if tr.Proxy == nil {
		tr.DialContext = safePublicDialContext
	}
	return &http.Client{
		Transport: tr,
		Timeout:   15 * time.Minute,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 5 {
				return fmt.Errorf("too many redirects")
			}
			_, err := validateMediaURL(req.URL.String(), false)
			return err
		},
	}
}

func isBlockedIP(ip net.IP) bool {
	if ip == nil {
		return true
	}
	if ip.IsLoopback() || ip.IsPrivate() || ip.IsUnspecified() || ip.IsMulticast() ||
		ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsInterfaceLocalMulticast() {
		return true
	}
	if v4 := ip.To4(); v4 != nil {
		// Carrier-grade NAT / shared address space.
		if v4[0] == 100 && v4[1] >= 64 && v4[1] <= 127 {
			return true
		}
		if v4[0] == 0 {
			return true
		}
	}
	return false
}

func validateMediaURL(raw string, allowPrivate bool) (*url.URL, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return nil, err
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return nil, fmt.Errorf("unsupported URL scheme")
	}
	if u.User != nil {
		return nil, fmt.Errorf("URL userinfo is not allowed")
	}
	host := u.Hostname()
	if host == "" {
		return nil, fmt.Errorf("URL host is empty")
	}
	if !allowPrivate {
		low := strings.ToLower(host)
		if low == "localhost" || strings.HasSuffix(low, ".localhost") {
			return nil, fmt.Errorf("local host is not allowed")
		}
		if ip := net.ParseIP(host); ip != nil && isBlockedIP(ip) {
			return nil, fmt.Errorf("private or local IP is not allowed")
		}
	}
	return u, nil
}

func safePublicDialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil {
		return nil, err
	}
	dialer := &net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}
	var lastErr error
	for _, ipAddr := range ips {
		if isBlockedIP(ipAddr.IP) {
			continue
		}
		conn, err := dialer.DialContext(ctx, network, net.JoinHostPort(ipAddr.IP.String(), port))
		if err == nil {
			return conn, nil
		}
		lastErr = err
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("no public IP address available for host")
	}
	return nil, lastErr
}

type mediaFetchResult struct {
	Bytes int64
}

func fetchMediaResource(
	ctx context.Context,
	client *http.Client,
	res DownloadResource,
	destPath string,
	maxBytes int64,
	onProgress func(downloaded, total int64),
	allowPrivate bool,
) (*mediaFetchResult, *ProviderError) {
	if _, err := validateMediaURL(res.URL, allowPrivate); err != nil {
		return nil, newProviderError(ErrUnsupported, "UNSAFE_URL", "下载地址不安全或不受支持: "+err.Error(), 0)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, res.URL, nil)
	if err != nil {
		return nil, newProviderError(ErrUnsupported, "BAD_DOWNLOAD_URL", err.Error(), 0)
	}
	req.Header.Set("User-Agent", "TagFlow/0.1 (music downloader)")
	for k, v := range res.Headers {
		if strings.TrimSpace(k) != "" && k != "Host" {
			req.Header.Set(k, v)
		}
	}
	resp, err := client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, newProviderError(ErrTemporary, "CANCELED", ctx.Err().Error(), 0)
		}
		return nil, newProviderError(ErrTemporary, "DOWNLOAD_NETWORK", "下载音频失败: "+err.Error(), 0)
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		switch resp.StatusCode {
		case http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound, http.StatusGone:
			return nil, newProviderError(ErrNotFound, "DOWNLOAD_EXPIRED", fmt.Sprintf("音频下载链接已失效 (HTTP %d)", resp.StatusCode), 0)
		case http.StatusTooManyRequests:
			return nil, newProviderError(ErrRateLimited, "DOWNLOAD_RATE_LIMITED", "音频服务器限流 (HTTP 429)", 10*time.Second)
		default:
			return nil, newProviderError(ErrTemporary, fmt.Sprintf("DOWNLOAD_HTTP_%d", resp.StatusCode), fmt.Sprintf("音频下载失败 (HTTP %d)", resp.StatusCode), 0)
		}
	}
	if resp.ContentLength > 0 {
		onProgress(0, resp.ContentLength)
		if resp.ContentLength > maxBytes {
			return nil, newProviderError(ErrUnsupported, "SIZE_LIMIT", "音频文件超过允许的最大体积", 0)
		}
	}

	out, err := os.OpenFile(destPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return nil, newProviderError(ErrTemporary, "IO_ERROR", "创建临时下载文件失败: "+err.Error(), 0)
	}
	defer out.Close()

	buf := make([]byte, 64*1024)
	var written int64
	for {
		if err := ctx.Err(); err != nil {
			return nil, newProviderError(ErrTemporary, "CANCELED", err.Error(), 0)
		}
		n, rerr := resp.Body.Read(buf)
		if n > 0 {
			if written+int64(n) > maxBytes {
				return nil, newProviderError(ErrUnsupported, "SIZE_LIMIT", "音频文件超过允许的最大体积", 0)
			}
			if _, werr := out.Write(buf[:n]); werr != nil {
				return nil, newProviderError(ErrTemporary, "IO_ERROR", "写入临时下载文件失败: "+werr.Error(), 0)
			}
			written += int64(n)
			onProgress(written, resp.ContentLength)
		}
		if rerr != nil {
			if rerr == io.EOF {
				break
			}
			return nil, newProviderError(ErrTemporary, "DOWNLOAD_INTERRUPTED", "下载中断: "+rerr.Error(), 0)
		}
	}
	if written == 0 {
		return nil, newProviderError(ErrInvalidResponse, "EMPTY_DOWNLOAD", "音频服务器返回空内容", 0)
	}
	if err := out.Sync(); err != nil {
		return nil, newProviderError(ErrTemporary, "IO_ERROR", "同步临时下载文件失败: "+err.Error(), 0)
	}
	return &mediaFetchResult{Bytes: written}, nil
}

// detectAudioExtension identifies a container from its magic bytes. It is only a
// first filter; TagLib must still be able to read properties before the file is accepted.
func detectAudioExtension(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	head := make([]byte, 64)
	n, err := io.ReadFull(f, head)
	if err != nil && err != io.ErrUnexpectedEOF && err != io.EOF {
		return "", err
	}
	head = head[:n]
	switch {
	case len(head) >= 4 && bytes.Equal(head[:4], []byte("fLaC")):
		return ".flac", nil
	case len(head) >= 3 && bytes.Equal(head[:3], []byte("ID3")):
		return ".mp3", nil
	case len(head) >= 2 && head[0] == 0xFF && head[1]&0xE0 == 0xE0:
		return ".mp3", nil
	case len(head) >= 12 && bytes.Equal(head[:4], []byte("RIFF")) && bytes.Equal(head[8:12], []byte("WAVE")):
		return ".wav", nil
	case len(head) >= 4 && bytes.Equal(head[:4], []byte("OggS")):
		if bytes.Contains(head, []byte("OpusHead")) {
			return ".opus", nil
		}
		return ".ogg", nil
	case len(head) >= 12 && bytes.Equal(head[4:8], []byte("ftyp")):
		return ".m4a", nil
	case len(head) >= 12 && bytes.Equal(head[:4], []byte("FORM")) && bytes.Equal(head[8:12], []byte("AIFF")):
		return ".aiff", nil
	case len(head) >= 4 && bytes.Equal(head[:4], []byte("MAC ")):
		return ".ape", nil
	case len(head) >= 4 && bytes.Equal(head[:4], []byte("wvpk")):
		return ".wv", nil
	case len(head) >= 16 && bytes.Equal(head[:16], []byte{0x30, 0x26, 0xB2, 0x75, 0x8E, 0x66, 0xCF, 0x11, 0xA6, 0xD9, 0x00, 0xAA, 0x00, 0x62, 0xCE, 0x6C}):
		return ".wma", nil
	default:
		return "", fmt.Errorf("无法识别的音频格式")
	}
}
