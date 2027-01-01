//go:build windows

package main

import (
	"crypto/aes"
	"crypto/cipher"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"unsafe"
)

type windowsDataBlob struct {
	cbData uint32
	pbData *byte
}

var (
	windowsCrypt32            = syscall.NewLazyDLL("crypt32.dll")
	windowsCryptUnprotectData = windowsCrypt32.NewProc("CryptUnprotectData")
	windowsKernel32           = syscall.NewLazyDLL("kernel32.dll")
	windowsLocalFree          = windowsKernel32.NewProc("LocalFree")
)

func dpapiUnprotect(data []byte) ([]byte, error) {
	if len(data) == 0 {
		return nil, errors.New("empty DPAPI blob")
	}
	in := windowsDataBlob{cbData: uint32(len(data)), pbData: &data[0]}
	var out windowsDataBlob
	r1, _, err := windowsCryptUnprotectData.Call(
		uintptr(unsafe.Pointer(&in)),
		0,
		0,
		0,
		0,
		0,
		uintptr(unsafe.Pointer(&out)),
	)
	runtime.KeepAlive(data)
	if r1 == 0 {
		return nil, err
	}
	if out.pbData == nil || out.cbData == 0 {
		return []byte{}, nil
	}
	defer windowsLocalFree.Call(uintptr(unsafe.Pointer(out.pbData)))
	buf := unsafe.Slice(out.pbData, int(out.cbData))
	res := make([]byte, len(buf))
	copy(res, buf)
	return res, nil
}

type windowsChromeDecryptor struct {
	aesKey []byte
}

func newChromeCookieDecryptor(userDataDir string) (chromeCookieDecryptor, error) {
	localStatePath := filepath.Join(userDataDir, "Local State")
	data, err := os.ReadFile(localStatePath)
	if err != nil {
		return nil, err
	}
	var state struct {
		OSCrypt struct {
			EncryptedKey string `json:"encrypted_key"`
		} `json:"os_crypt"`
	}
	if err := json.Unmarshal(data, &state); err != nil {
		return nil, err
	}
	encoded := strings.TrimSpace(state.OSCrypt.EncryptedKey)
	if encoded == "" {
		return nil, errors.New("Local State 中没有 Chrome 加密密钥")
	}
	keyBytes, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return nil, err
	}
	if strings.HasPrefix(string(keyBytes), "DPAPI") {
		keyBytes = keyBytes[len("DPAPI"):]
	}
	key, err := dpapiUnprotect(keyBytes)
	if err != nil {
		return nil, err
	}
	if len(key) != 32 {
		return nil, errors.New("Chrome 安全存储密钥长度异常")
	}
	return &windowsChromeDecryptor{aesKey: key}, nil
}

func (d *windowsChromeDecryptor) Decrypt(hostKey string, encrypted []byte) (string, error) {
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
		block, err := aes.NewCipher(d.aesKey)
		if err == nil {
			gcm, gerr := cipher.NewGCM(block)
			if gerr == nil && len(payload) >= gcm.NonceSize()+gcm.Overhead() {
				nonce := payload[:gcm.NonceSize()]
				ciphertext := payload[gcm.NonceSize():]
				if plain, openErr := gcm.Open(nil, nonce, ciphertext, nil); openErr == nil {
					return string(plain), nil
				}
			}
		}
		// Very old Chrome builds stored `v10` + a DPAPI blob directly.
		if plain, dpapiErr := dpapiUnprotect(payload); dpapiErr == nil {
			return string(plain), nil
		}
		return "", errors.New("Chrome v10 Cookie 解密失败")
	case "v20":
		return "", errChromeAppBoundCookie
	default:
		plain, err := dpapiUnprotect(encrypted)
		if err != nil {
			return "", err
		}
		return string(plain), nil
	}
}
