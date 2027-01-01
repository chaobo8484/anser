//go:build darwin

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

type darwinChromeDecryptor struct {
	key []byte
}

func darwinSafeStoragePassword() (string, error) {
	services := []string{
		"Chrome Safe Storage",
		"Chromium Safe Storage",
		"Microsoft Edge Safe Storage",
	}
	for _, service := range services {
		out, err := exec.Command("security", "find-generic-password", "-w", "-s", service).Output()
		if err != nil {
			continue
		}
		if pw := strings.TrimSpace(string(out)); pw != "" {
			return pw, nil
		}
	}
	return "", errors.New("无法从 Keychain 读取 Chrome Safe Storage")
}

func newChromeCookieDecryptor(userDataDir string) (chromeCookieDecryptor, error) {
	password, err := darwinSafeStoragePassword()
	if err != nil {
		return nil, err
	}
	key := pbkdf2.Key([]byte(password), []byte("saltysalt"), 1003, 16, sha1.New)
	return &darwinChromeDecryptor{key: key}, nil
}

func (d *darwinChromeDecryptor) Decrypt(hostKey string, encrypted []byte) (string, error) {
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
