// Copyright (c) 2026 song08
// SPDX-License-Identifier: MIT

package web

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"mtun/internal/backup"
	"mtun/internal/config"
	"mtun/internal/webx"
)

// handleBackup 导出或恢复服务端的配置与状态文件。
// GET 直接下载备份；POST 用备份覆盖当前文件（需 PIN）后重启服务端。
func (s *Server) handleBackup(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		ar, err := backup.Export(s.cfgPath, config.RoleServer)
		if err != nil {
			webx.WriteError(w, http.StatusInternalServerError, err)
			return
		}
		data, err := backup.Encode(ar)
		if err != nil {
			webx.WriteError(w, http.StatusInternalServerError, err)
			return
		}
		name := "mtun-server-backup-" + time.Now().Format("20060102-150405") + ".json"
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("Content-Disposition", `attachment; filename="`+name+`"`)
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write(data)
		s.log.Info("已导出备份", "files", ar.FileCount())
	case http.MethodPost:
		s.handleBackupRestore(w, r)
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}

// handleBackupRestore 用上传的备份覆盖配置与状态文件。
// 恢复内容可能包含面板端口、登录密码与 PIN，因此需要 PIN 并自动重启服务端。
func (s *Server) handleBackupRestore(w http.ResponseWriter, r *http.Request) {
	if !isJSON(r) {
		webx.WriteError(w, http.StatusUnsupportedMediaType, errors.New("请求需为 application/json"))
		return
	}
	var req struct {
		PIN     string          `json:"pin"`
		Archive json.RawMessage `json:"archive"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 32<<20)
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		webx.WriteError(w, http.StatusBadRequest, fmt.Errorf("请求格式错误: %w", err))
		return
	}
	if err := s.requirePIN(strings.TrimSpace(req.PIN)); err != nil {
		s.writePINError(w, err)
		return
	}
	ar, err := backup.Decode(req.Archive)
	if err != nil {
		webx.WriteError(w, http.StatusBadRequest, err)
		return
	}
	names, err := backup.Restore(s.cfgPath, config.RoleServer, ar)
	if err != nil {
		webx.WriteError(w, http.StatusBadRequest, err)
		return
	}
	s.log.Info("备份已恢复", "files", len(names))
	if err := s.restartFn(); err != nil {
		webx.WriteJSON(w, map[string]any{
			"ok":         true,
			"files":      names,
			"restarting": false,
			"message":    "已恢复文件，但自动重启失败，请手动重启服务端",
		})
		return
	}
	webx.WriteJSON(w, map[string]any{"ok": true, "files": names, "restarting": true})
	go func() {
		time.Sleep(time.Second)
		s.exitFn()
	}()
}
