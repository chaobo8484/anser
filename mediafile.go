package main

import (
	"encoding/base64"
	"fmt"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strings"
)

// LocalMediaFile is a media file chosen through the native file dialog,
// returned to the canvas as base64 so the WebView can build a File/Blob
// without direct filesystem access.
type LocalMediaFile struct {
	Name string `json:"name"`
	Mime string `json:"mime"`
	Data string `json:"data"`
}

// PickLocalMediaFile opens the native file picker (starting at startDir when
// provided) and returns the selected media file encoded as base64.
func (a *AppService) PickLocalMediaFile(startDir string) (LocalMediaFile, error) {
	if appRef == nil {
		return LocalMediaFile{}, fmt.Errorf("应用未就绪")
	}
	dialog := appRef.Dialog.OpenFile()
	dialog.SetTitle("选择图片或视频")
	dialog.CanChooseFiles(true)
	dialog.CanChooseDirectories(false)
	dialog.AddFilter("图片和视频", "*.png;*.jpg;*.jpeg;*.gif;*.webp;*.bmp;*.avif;*.svg;*.mp4;*.webm;*.mov;*.m4v;*.ogv")
	if dir := strings.TrimSpace(startDir); dir != "" {
		if info, err := os.Stat(dir); err == nil && info.IsDir() {
			dialog.SetDirectory(dir)
		}
	}
	path, err := dialog.PromptForSingleSelection()
	if err != nil {
		return LocalMediaFile{}, fmt.Errorf("打开文件选择框失败: %w", err)
	}
	if strings.TrimSpace(path) == "" {
		return LocalMediaFile{}, nil
	}
	return readLocalMediaFile(path)
}

func readLocalMediaFile(path string) (LocalMediaFile, error) {
	clean := strings.TrimSpace(path)
	if clean == "" {
		return LocalMediaFile{}, fmt.Errorf("未选择文件")
	}
	info, err := os.Stat(clean)
	if err != nil || info.IsDir() {
		return LocalMediaFile{}, fmt.Errorf("无法读取该文件")
	}
	data, err := os.ReadFile(clean)
	if err != nil {
		return LocalMediaFile{}, fmt.Errorf("读取文件失败: %w", err)
	}
	mimeType := mime.TypeByExtension(strings.ToLower(filepath.Ext(clean)))
	if mimeType == "" {
		mimeType = http.DetectContentType(data)
	}
	if i := strings.IndexByte(mimeType, ';'); i >= 0 {
		mimeType = strings.TrimSpace(mimeType[:i])
	}
	return LocalMediaFile{
		Name: filepath.Base(clean),
		Mime: mimeType,
		Data: base64.StdEncoding.EncodeToString(data),
	}, nil
}
