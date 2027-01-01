//go:build linux

package main

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/sha1"
	"errors"
	"os/exec"
	"strings"

	"golang.org/x/crypto/pbkdf2"
)

type linuxChromeDecryptor struct {
	key []byte
}

func linuxSafeStoragePassword() string {
	lookups := [][]string{
		{"secret-tool", "lookup", "application", "chrome"},
		{"secret-tool", "lookup", "application", "chromium"},
		{"secret-tool", "lookup", "application", "google-chrome"},
		{"secret-tool", "lookup", "application", "microsoft-edge"},
	}
	for _, args := range lookups {
		out, err := exec.Command(args[0], args[1:]...).Output()
		if err != nil {
			continue
		}
		if pw := strings.TrimSpace(string(out)); pw != "" {
			return pw
		}
	}
	// Chromium's historical fallback password on Linux when no keyring is used.
	return "peanuts"
}

func newChromeCookieDecryptor(userDataDir string) (chromeCookieDecryptor, error) {
	password := linuxSafeStoragePassword()
	key := pbkdf2.Key([]byte(password), []byte("saltysalt"), 1, 16, sha1.New)
	return &linuxChromeDecryptor{key: key}, nil
}

func (d *linuxChromeDecryptor) Decrypt(hostKey string, encrypted []byte) (string, error) {
	if len(encrypted) == 0 {
		return "", nil
	}
	prefix := ""
	if len(encrypted) >= 3 {
		prefix = string(encrypted[:3])
	}
	switch prefix {
	case "v10", "v11":
		payload := encrypted[3:]
		if len(payload) == 0 || len(payload)%aes.BlockSize != 0 {
			return "", errors.New("Chrome Cookie 密文长度异常")
		}
		block, err := aes.NewCipher(d.key)
		if err != nil {
			return "", err
		}
		iv := []byte("                ")
		out := make([]byte, len(payload))
		cipher.NewCBCDecrypter(block, iv).CryptBlocks(out, payload)
		unpadded, err := pkcs7Unpad(out, aes.BlockSize)
		if err != nil {
			return "", err
		}
		return string(unpadded), nil
	case "v20":
		return "", errChromeAppBoundCookie
	default:
		return "", errors.New("未知的 Chrome Cookie 加密格式")
	}
}
