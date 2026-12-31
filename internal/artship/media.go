package artship

import (
	"context"
	"errors"
	"io"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const maxMedia = 1 << 30

// 仅向明确的公开服务拨号。校验和连接使用同一 IP，连接池不经过环境代理。
var excludedNetworks = []netip.Prefix{
	netip.MustParsePrefix("100.64.0.0/10"), netip.MustParsePrefix("192.0.0.0/24"), netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("192.88.99.0/24"), netip.MustParsePrefix("198.18.0.0/15"), netip.MustParsePrefix("198.51.100.0/24"),
	netip.MustParsePrefix("203.0.113.0/24"), netip.MustParsePrefix("240.0.0.0/4"), netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("2001::/23"), netip.MustParsePrefix("2001:db8::/32"), netip.MustParsePrefix("2002::/16"), netip.MustParsePrefix("3fff::/20"),
}
var ipv6Global = netip.MustParsePrefix("2000::/3")

func publicIP(ip netip.Addr) bool {
	ip = ip.Unmap()
	if !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.Is6() && !ipv6Global.Contains(ip) {
		return false
	}
	for _, network := range excludedNetworks {
		if network.Contains(ip) {
			return false
		}
	}
	return true
}

func dialPublic(ctx context.Context, network, address string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil || port != "443" || (host != "artship.top" && host != "cdn.artship.top") {
		return nil, errors.New("不支持该服务地址")
	}
	addrs, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
	if err != nil {
		return nil, errors.New("视频服务解析失败")
	}
	for _, ip := range addrs {
		if !publicIP(ip) {
			return nil, errors.New("视频服务网络地址无效")
		}
	}
	dialer := net.Dialer{Timeout: 10 * time.Second}
	for _, ip := range addrs {
		if c, e := dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), port)); e == nil {
			return c, nil
		}
	}
	return nil, errors.New("视频服务连接失败")
}

func validCDN(link string) bool {
	u, err := url.Parse(link)
	return len(link) <= 8192 && err == nil && u.Scheme == "https" && u.Host == "cdn.artship.top" && u.User == nil && u.Fragment == "" && u.Path != ""
}

var singleRange = regexp.MustCompile(`^bytes=(?:[0-9]{1,18}-[0-9]{0,18}|-[0-9]{1,18})$`)
var partialRange = regexp.MustCompile(`^bytes ([0-9]{1,18})-([0-9]{1,18})/([0-9]{1,18})$`)
var unsatisfied = regexp.MustCompile(`^bytes \*/[0-9]{1,18}$`)

func validRange(want string) bool {
	if !singleRange.MatchString(want) {
		return false
	}
	a, b, _ := strings.Cut(strings.TrimPrefix(want, "bytes="), "-")
	start, _ := strconv.ParseInt(a, 10, 64)
	end, _ := strconv.ParseInt(b, 10, 64)
	if a == "" {
		return end > 0
	}
	return b == "" || end >= start
}

func validPartial(hdr, want string, length int64) bool {
	m := partialRange.FindStringSubmatch(hdr)
	if m == nil || !singleRange.MatchString(want) {
		return false
	}
	n := func(s string) int64 { v, _ := strconv.ParseInt(s, 10, 64); return v }
	start, end, total := n(m[1]), n(m[2]), n(m[3])
	if end < start || end >= total || total > maxMedia || length >= 0 && length != end-start+1 {
		return false
	}
	a, b, _ := strings.Cut(strings.TrimPrefix(want, "bytes="), "-")
	if a == "" {
		return start == max(0, total-n(b)) && end == total-1
	}
	if start != n(a) {
		return false
	}
	return b == "" || end <= n(b)
}

type boundedBody struct {
	io.ReadCloser
	remaining int64
	exact     bool
}

func (b *boundedBody) Read(buf []byte) (int, error) {
	if len(buf) == 0 {
		return 0, nil
	}
	if b.remaining == 0 {
		var extra [1]byte
		if n, err := b.ReadCloser.Read(extra[:]); n > 0 {
			return 0, errors.New("视频内容超出长度限制")
		} else {
			return 0, err
		}
	}
	n, err := b.ReadCloser.Read(buf[:min(int64(len(buf)), b.remaining)])
	b.remaining -= int64(n)
	if b.exact && b.remaining > 0 && err == io.EOF {
		return n, io.ErrUnexpectedEOF
	}
	return n, err
}

// 重建响应，禁止向客户端返回 Location、Cookie、认证头、内部 URL 和源站错误正文。
func cleanResponse(res *http.Response, want string) (*http.Response, error) {
	out := &http.Response{Header: make(http.Header), StatusCode: res.StatusCode, Body: http.NoBody, ContentLength: 0}
	header := res.Header.Get("Content-Range")
	switch res.StatusCode {
	case http.StatusNotFound, http.StatusGone, http.StatusRequestedRangeNotSatisfiable:
		res.Body.Close()
		if res.StatusCode == 416 && unsatisfied.MatchString(header) {
			out.Header.Set("Content-Range", header)
		}
		return out, nil
	case http.StatusOK, http.StatusPartialContent:
	default:
		res.Body.Close()
		return nil, errors.New("视频暂不可用")
	}
	kind, _, _ := mime.ParseMediaType(res.Header.Get("Content-Type"))
	switch kind {
	case "video/mp4", "video/quicktime", "video/webm":
	case "application/octet-stream":
		kind = "video/mp4"
	default:
		res.Body.Close()
		return nil, errors.New("无法识别视频格式")
	}
	encoding := res.Header.Get("Content-Encoding")
	if res.ContentLength > maxMedia || encoding != "" && encoding != "identity" {
		res.Body.Close()
		return nil, errors.New("视频大小或编码不受支持")
	}
	limit := int64(maxMedia)
	if res.StatusCode == 206 {
		if !validPartial(header, want, res.ContentLength) {
			res.Body.Close()
			return nil, errors.New("视频分段响应无效")
		}
		parts := partialRange.FindStringSubmatch(header)
		start, _ := strconv.ParseInt(parts[1], 10, 64)
		end, _ := strconv.ParseInt(parts[2], 10, 64)
		limit = end - start + 1
		out.Header.Set("Content-Range", header)
	}
	out.ContentLength = res.ContentLength
	if res.StatusCode == 206 {
		out.ContentLength = limit
	}
	if out.ContentLength >= 0 {
		limit = out.ContentLength
		out.Header.Set("Content-Length", strconv.FormatInt(out.ContentLength, 10))
	}
	if res.Header.Get("Accept-Ranges") == "bytes" || res.StatusCode == 206 {
		out.Header.Set("Accept-Ranges", "bytes")
	}
	out.Header.Set("Content-Type", kind)
	if res.Request != nil && res.Request.Method == "HEAD" {
		res.Body.Close()
	} else {
		out.Body = &boundedBody{ReadCloser: res.Body, remaining: limit, exact: out.ContentLength >= 0}
	}
	return out, nil
}

func (p *provider) Media(ctx context.Context, key, id, link, method, byteRange string) (*http.Response, error) {
	if method != "GET" && method != "HEAD" || !taskID.MatchString(id) {
		return nil, errors.New("无效的视频请求")
	}
	if byteRange != "" && !validRange(byteRange) {
		return &http.Response{StatusCode: 416, Body: http.NoBody, Header: make(http.Header)}, nil
	}
	protected := link == "/v1/videos/"+id+"/content"
	if protected {
		if strings.TrimSpace(key) == "" {
			return nil, errors.New("未设置渠道凭据")
		}
		link = origin + link
	}
	for hop := 0; hop < 4; hop++ {
		// 即使初始请求使用鉴权路径，跳转也只能指向无凭据的可信 CDN。
		auth := protected && hop == 0
		if !auth && !validCDN(link) {
			return nil, errors.New("视频地址不受信任")
		}
		req, err := http.NewRequestWithContext(ctx, method, link, nil)
		if err != nil {
			return nil, errors.New("视频地址无效")
		}
		if auth {
			req.Header.Set("Authorization", "Bearer "+key)
		}
		if byteRange != "" {
			req.Header.Set("Range", byteRange)
		}
		req.Header.Set("Accept-Encoding", "identity")
		res, err := p.mediaClient.Do(req)
		if err != nil {
			return nil, errors.New("视频下载失败")
		}
		switch res.StatusCode {
		case 301, 302, 303, 307, 308:
			res.Body.Close()
			next, err := res.Location()
			if err != nil {
				return nil, errors.New("视频跳转地址无效")
			}
			link = next.String()
		default:
			return cleanResponse(res, byteRange)
		}
	}
	return nil, errors.New("视频跳转次数超限")
}
