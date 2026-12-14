package fetch

import (
	"encoding/base64"
	"math"
	"mime"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Fanju6/NetProxy-Magisk/src/native/netproxy/internal/provider"
)

func parseMetadata(response *http.Response) Metadata {
	metadata := Metadata{
		StatusCode:         response.StatusCode,
		ETag:               response.Header.Get("ETag"),
		LastModified:       response.Header.Get("Last-Modified"),
		ContentDisposition: response.Header.Get("Content-Disposition"),
		ProfileTitle:       decodeHeaderValue(response.Header.Get("Profile-Title")),
		ProfileWebPageURL:  response.Header.Get("Profile-Web-Page-URL"),
	}
	if metadata.ContentDisposition != "" {
		metadata.FileName = decodeDispositionFileName(metadata.ContentDisposition)
	}
	if rawInterval := strings.TrimSpace(response.Header.Get("Profile-Update-Interval")); rawInterval != "" {
		const secondsPerHour = int64(time.Hour / time.Second)
		if hours, err := strconv.ParseInt(rawInterval, 10, 64); err == nil && hours > 0 && hours <= math.MaxInt64/secondsPerHour {
			seconds := hours * secondsPerHour
			metadata.UpdateIntervalSeconds = &seconds
		} else {
			metadata.Diagnostics = append(metadata.Diagnostics, provider.Diagnostic{
				Code: "header.profile_update_interval_invalid", Message: "invalid profile-update-interval header",
			})
		}
	}
	metadata.Usage, metadata.Diagnostics = parseUsage(response.Header.Get("Subscription-Userinfo"), metadata.Diagnostics)
	return metadata
}

func parseUsage(value string, diagnostics []provider.Diagnostic) (*Usage, []provider.Diagnostic) {
	if strings.TrimSpace(value) == "" {
		return nil, diagnostics
	}
	usage := &Usage{}
	valid := false
	for part := range strings.SplitSeq(value, ";") {
		key, rawValue, found := strings.Cut(strings.TrimSpace(part), "=")
		if !found {
			continue
		}
		// 空值是合法写法：机场用 expire= 表示永不过期，不应记为畸形字段
		if strings.TrimSpace(rawValue) == "" {
			continue
		}
		number, err := strconv.ParseInt(strings.TrimSpace(rawValue), 10, 64)
		if err != nil || number < 0 {
			diagnostics = append(diagnostics, provider.Diagnostic{
				Source:  strings.ToLower(strings.TrimSpace(key)),
				Code:    "header.subscription_userinfo_invalid",
				Message: "invalid subscription-userinfo field",
			})
			continue
		}
		switch strings.ToLower(strings.TrimSpace(key)) {
		case "upload":
			usage.Upload = &number
		case "download":
			usage.Download = &number
		case "total":
			usage.Total = &number
		case "expire":
			usage.Expire = &number
		default:
			continue
		}
		valid = true
	}
	if !valid {
		return nil, diagnostics
	}
	return usage, diagnostics
}

// decodeHeaderValue 解码订阅服务返回的标题类响应头。
// 依次尝试机场惯用的 base64: 前缀与标准 RFC 2047 编码字；均不适用时原样返回。
func decodeHeaderValue(value string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return ""
	}
	// 机场普遍使用 "base64:<标准 base64>" 携带非 ASCII 标题，非标准但事实通行
	if rest, found := cutPrefixFold(value, "base64:"); found {
		if decoded, err := base64.StdEncoding.DecodeString(strings.TrimSpace(rest)); err == nil {
			if text := strings.TrimSpace(string(decoded)); text != "" && utf8.ValidString(text) {
				return text
			}
		}
	}
	decoded, err := new(mime.WordDecoder).DecodeHeader(value)
	if err != nil {
		return value
	}
	return decoded
}

// cutPrefixFold 按大小写不敏感方式切除前缀
func cutPrefixFold(value, prefix string) (string, bool) {
	if len(value) < len(prefix) || !strings.EqualFold(value[:len(prefix)], prefix) {
		return value, false
	}
	return value[len(prefix):], true
}

// decodeDispositionFileName 从 Content-Disposition 取出订阅名。
// mime.ParseMediaType 已处理 RFC 5987 的 filename*=UTF-8”xxx；但普通
// filename="xxx" 携带原始 UTF-8 字节时会被按 latin-1 逐字节解读成乱码，
// 需要还原。同时兼容部分服务对 filename 做百分号编码的写法。
func decodeDispositionFileName(disposition string) string {
	if strings.TrimSpace(disposition) == "" {
		return ""
	}
	_, parameters, err := mime.ParseMediaType(disposition)
	if err != nil {
		return ""
	}
	name := strings.TrimSpace(parameters["filename"])
	if name == "" {
		return ""
	}
	if !utf8.ValidString(name) {
		// 原始 ISO-8859-1 字节逐字节映射为 Unicode 码点
		var converted strings.Builder
		converted.Grow(len(name) * 2)
		for index := 0; index < len(name); index++ {
			converted.WriteRune(rune(name[index]))
		}
		name = converted.String()
	} else {
		// UTF-8 字节被误按 Latin-1 解码的还原：每个 rune 实际是一个原始字节
		hasHighLatin1 := false
		raw := make([]byte, 0, len(name))
		for _, r := range name {
			if r > 0xFF {
				raw = nil
				break
			}
			if r >= 0x80 {
				hasHighLatin1 = true
			}
			raw = append(raw, byte(r))
		}
		if hasHighLatin1 && len(raw) > 0 && utf8.Valid(raw) {
			name = string(raw)
		}
	}
	if strings.Contains(name, "%") {
		// PathUnescape 而非 QueryUnescape：后者会把 '+' 变成空格，破坏字面加号
		if decoded, err := url.PathUnescape(name); err == nil && strings.TrimSpace(decoded) != "" {
			name = strings.TrimSpace(decoded)
		}
	}
	// 防路径注入：文件名可能被用于展示与命名，不允许携带路径分隔符
	name = path.Base(strings.ReplaceAll(name, "\\", "/"))
	switch name {
	case ".", "..", "/":
		return ""
	}
	lower := strings.ToLower(name)
	for _, extension := range []string{".yaml", ".yml", ".txt", ".json"} {
		if strings.HasSuffix(lower, extension) {
			name = name[:len(name)-len(extension)]
			break
		}
	}
	return strings.TrimSpace(name)
}

func allowedCustomHeader(key string) bool {
	switch strings.ToLower(strings.TrimSpace(key)) {
	case "user-agent", "x-hwid", "if-none-match", "if-modified-since", "host", "content-length":
		return false
	default:
		return true
	}
}
