package main

import (
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

type chromeCookieDecryptor interface {
	Decrypt(hostKey string, encrypted []byte) (string, error)
}

type chromeCookieRow struct {
	HostKey        string
	Name           string
	Path           string
	ExpiresUTC     int64
	Secure         bool
	HTTPOnly       bool
	Value          string
	EncryptedValue []byte
}

var errChromeAppBoundCookie = errors.New("cookie uses Chrome App-Bound Encryption (v20)")

// Chrome's Windows/Linux/macOS cookies use microseconds since 1601-01-01 UTC.
const chromeCookieEpochMicros = 11644473600000000

// ImportChromeCookies imports cookies from the selected Chrome/Chromium profile
// into Anser's persistent proxy cookie jar. domainFilter may be empty to import
// every cookie, or a comma/space-separated list such as "douyin.com,bilibili.com".
func (s *WebPreviewService) ImportChromeCookies(profileID, domainFilter string) (*ChromeCookieImportResult, error) {
	ensureWebProxy()
	jar := webProxyCookieJar
	if jar == nil {
		return nil, errors.New("网页 Cookie 存储不可用")
	}
	profileDir := filepath.Clean(strings.TrimSpace(profileID))
	if profileDir == "" || profileDir == "." {
		return nil, errors.New("请选择 Chrome Profile")
	}
	info, err := os.Stat(profileDir)
	if err != nil || !info.IsDir() {
		return nil, errors.New("Chrome Profile 目录不存在")
	}
	cookieDB := findChromeCookieDB(profileDir)
	if cookieDB == "" {
		return nil, errors.New("该 Chrome Profile 中没有找到 Cookies 数据库")
	}
	userDataDir := filepath.Dir(profileDir)
	profileName := readChromeProfileName(profileDir, filepath.Base(profileDir))
	filters := parseChromeDomainFilter(domainFilter)

	decryptor, decryptInitErr := newChromeCookieDecryptor(userDataDir)
	rows, err := readChromeCookies(cookieDB)
	if err != nil {
		return nil, fmt.Errorf("读取 Chrome Cookies 失败：%w", err)
	}

	result := &ChromeCookieImportResult{
		ProfileName: profileName,
		Total:       len(rows),
	}
	now := time.Now()
	imported := make([]storedWebCookie, 0, len(rows))
	appBoundSkipped := 0
	decryptFailed := 0
	for _, row := range rows {
		if !matchChromeDomainFilter(row.HostKey, filters) {
			result.Skipped++
			continue
		}
		hostKey := strings.ToLower(strings.TrimSpace(row.HostKey))
		hostOnly := !strings.HasPrefix(hostKey, ".")
		domain := strings.TrimPrefix(hostKey, ".")
		name := strings.TrimSpace(row.Name)
		if domain == "" || name == "" {
			result.Skipped++
			continue
		}
		var value string
		if len(row.EncryptedValue) > 0 {
			if decryptor == nil {
				decryptFailed++
				result.Failed++
				continue
			}
			decrypted, decErr := decryptor.Decrypt(hostKey, row.EncryptedValue)
			if decErr != nil {
				if errors.Is(decErr, errChromeAppBoundCookie) {
					appBoundSkipped++
				}
				decryptFailed++
				result.Failed++
				continue
			}
			value = finalizeChromeCookieValue(hostKey, decrypted)
		} else {
			value = row.Value
		}
		var expires *time.Time
		if row.ExpiresUTC > 0 {
			unixMicros := row.ExpiresUTC - chromeCookieEpochMicros
			if unixMicros <= 0 {
				result.Skipped++
				continue
			}
			t := time.UnixMicro(unixMicros)
			if !t.After(now) {
				result.Skipped++
				continue
			}
			expires = &t
		}
		path := row.Path
		if path == "" || !strings.HasPrefix(path, "/") {
			path = "/"
		}
		imported = append(imported, storedWebCookie{
			Name:     name,
			Value:    value,
			Domain:   domain,
			Path:     path,
			HostOnly: hostOnly,
			Secure:   row.Secure,
			HttpOnly: row.HTTPOnly,
			Expires:  expires,
		})
	}
	result.Imported = jar.importStoredCookies(imported)
	if decryptFailed > 0 {
		if appBoundSkipped > 0 {
			result.Warning = fmt.Sprintf(
				"有 %d 个 Cookie 使用 Chrome 新版 App-Bound 加密（v20），暂时无法自动解密，已跳过。可尝试先在 Chrome 中退出再重新导入，或直接在画布中重新登录。",
				appBoundSkipped,
			)
		} else if decryptInitErr != nil {
			result.Warning = "部分 Cookie 无法解密：" + decryptInitErr.Error()
		} else {
			result.Warning = fmt.Sprintf("有 %d 个 Cookie 无法解密，已跳过。", decryptFailed)
		}
	}
	return result, nil
}

func parseChromeDomainFilter(raw string) []string {
	fields := strings.FieldsFunc(raw, func(r rune) bool {
		return r == ',' || r == '，' || r == ';' || r == ' ' || r == '\t' || r == '\n' || r == '\r'
	})
	var out []string
	seen := map[string]bool{}
	for _, field := range fields {
		v := strings.TrimSpace(strings.ToLower(field))
		if v == "" {
			continue
		}
		if strings.Contains(v, "://") {
			if u, err := url.Parse(v); err == nil && u.Host != "" {
				v = u.Hostname()
			}
		} else if slash := strings.IndexByte(v, '/'); slash >= 0 {
			v = v[:slash]
		}
		v = strings.TrimPrefix(v, ".")
		if colon := strings.IndexByte(v, ':'); colon >= 0 {
			v = v[:colon]
		}
		v = strings.TrimPrefix(v, "www.")
		if v == "" || seen[v] {
			continue
		}
		seen[v] = true
		out = append(out, v)
	}
	return out
}

func matchChromeDomainFilter(hostKey string, filters []string) bool {
	if len(filters) == 0 {
		return true
	}
	host := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(hostKey)), ".")
	if colon := strings.IndexByte(host, ':'); colon >= 0 {
		host = host[:colon]
	}
	for _, filter := range filters {
		filter = strings.TrimPrefix(strings.ToLower(strings.TrimSpace(filter)), ".")
		if filter == "" {
			continue
		}
		if host == filter || strings.HasSuffix(host, "."+filter) {
			return true
		}
	}
	return false
}

func pkcs7Unpad(data []byte, blockSize int) ([]byte, error) {
	if len(data) == 0 || len(data)%blockSize != 0 {
		return nil, errors.New("invalid PKCS7 data")
	}
	pad := int(data[len(data)-1])
	if pad == 0 || pad > blockSize || pad > len(data) {
		return nil, errors.New("invalid PKCS7 padding")
	}
	for _, b := range data[len(data)-pad:] {
		if int(b) != pad {
			return nil, errors.New("invalid PKCS7 padding")
		}
	}
	return data[:len(data)-pad], nil
}

func finalizeChromeCookieValue(hostKey string, value string) string {
	raw := []byte(value)
	if len(raw) <= 32 {
		return value
	}
	sumRaw := sha256.Sum256([]byte(hostKey))
	if subtle.ConstantTimeCompare(raw[:32], sumRaw[:]) == 1 {
		return string(raw[32:])
	}
	if trimmed := strings.TrimPrefix(hostKey, "."); trimmed != hostKey {
		sumTrim := sha256.Sum256([]byte(trimmed))
		if subtle.ConstantTimeCompare(raw[:32], sumTrim[:]) == 1 {
			return string(raw[32:])
		}
	}
	return value
}

func copyChromeCookieDB(src string) (string, func(), error) {
	dir, err := os.MkdirTemp("", "anser-chrome-cookies-*")
	if err != nil {
		return "", nil, err
	}
	cleanup := func() { _ = os.RemoveAll(dir) }
	dst := filepath.Join(dir, "Cookies")
	if err := copyFileBytes(src, dst); err != nil {
		cleanup()
		return "", nil, fmt.Errorf("Chrome 可能正在运行并占用了 Cookies 数据库，请完全退出 Chrome 后重试（%w）", err)
	}
	for _, suffix := range []string{"-wal", "-shm", "-journal"} {
		if _, err := os.Stat(src + suffix); err == nil {
			_ = copyFileBytes(src+suffix, dst+suffix)
		}
	}
	// modernc sqlite may lock or create sidecars in the temp dir; that is fine.
	return dst, cleanup, nil
}

func copyFileBytes(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}

func readChromeCookies(dbPath string) ([]chromeCookieRow, error) {
	snapshot, cleanup, err := copyChromeCookieDB(dbPath)
	if err != nil {
		return nil, err
	}
	defer cleanup()
	db, err := sql.Open("sqlite", snapshot)
	if err != nil {
		return nil, err
	}
	defer db.Close()
	// Some Chrome versions add columns; only select the columns present in all
	// modern cookie stores.
	rows, err := db.Query(`SELECT host_key, name, path, expires_utc, is_secure, is_httponly, value, encrypted_value FROM cookies`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []chromeCookieRow
	for rows.Next() {
		var hostKey, name, path string
		var expiresUTC sql.NullInt64
		var secure, httpOnly sql.NullInt64
		var value sql.NullString
		var encrypted []byte
		if err := rows.Scan(&hostKey, &name, &path, &expiresUTC, &secure, &httpOnly, &value, &encrypted); err != nil {
			return nil, err
		}
		out = append(out, chromeCookieRow{
			HostKey:        hostKey,
			Name:           name,
			Path:           path,
			ExpiresUTC:     expiresUTC.Int64,
			Secure:         secure.Int64 != 0,
			HTTPOnly:       httpOnly.Int64 != 0,
			Value:          value.String,
			EncryptedValue: encrypted,
		})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}
