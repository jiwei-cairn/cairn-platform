// export.go — 导出已安装服务为 .cairnpkg（decisions.md D9：闭环出口）。
//
// 导出内容 = 服务目录当前产物（bin/dependencies/config）+ 安装清单快照
// 重新打包。这是唯一的打包出口，可用于本地升级、回退或放到 Hub 分发。
package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/jiwei-cairn/cairn-platform/internal/logx"
	"github.com/jiwei-cairn/cairn-platform/internal/pack"
	"github.com/jiwei-cairn/cairn-platform/internal/store"

	"github.com/go-chi/chi/v5"
	"gorm.io/gorm"
	goruntime "runtime"
)

// ExportService GET /api/services/{id}/export：导出当前服务为 .cairnpkg。
func (s *Server) ExportService(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.Atoi(chi.URLParam(r, "id"))
	if err != nil {
		fail(w, http.StatusBadRequest, "无效的 ID")
		return
	}
	var def store.Service
	if err := s.DB.First(&def, "id = ?", id).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			fail(w, http.StatusNotFound, "服务不存在")
		} else {
			fail(w, http.StatusInternalServerError, err.Error())
		}
		return
	}

	outPath, name, err := s.buildExportPackage(&def)
	if err != nil {
		fail(w, http.StatusConflict, err.Error())
		return
	}
	defer func() {
		_ = os.Remove(outPath)
	}()

	f, err := os.Open(outPath)
	if err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	defer f.Close()
	st, _ := f.Stat()

	logx.Module("api").Info("导出服务包", "svc", def.Name, "version", def.Version, "file", name)
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", `attachment; filename="`+name+`"`)
	w.Header().Set("Content-Length", strconv.FormatInt(st.Size(), 10))
	if _, err := io.Copy(w, f); err != nil {
		logx.Module("api").Warn("导出传输中断", "err", err)
	}
}

// buildExportPackage 把当前服务安装态打包为 .cairnpkg（落临时文件）。
// 返回临时文件路径与规范文件名；调用方负责 os.Remove(path)。
// 导出（D9）与发布上传共用；错误可直接展示给用户。
//
// 清单来源只有一个：安装时记录的清单快照（files[] 完整）。没有快照的服务
// 不是经安装包装进来的，无法导出——不再从磁盘现场合成清单。
func (s *Server) buildExportPackage(def *store.Service) (path, name string, err error) {
	if strings.TrimSpace(def.Version) == "" {
		return "", "", fmt.Errorf("服务没有版本记录，无法导出")
	}
	svcDir := filepath.Join(s.installRoot(), def.Name)
	if _, err := os.Stat(svcDir); err != nil {
		return "", "", fmt.Errorf("服务产物目录缺失: %s", svcDir)
	}

	m := new(pack.Manifest)
	if err := json.Unmarshal(def.Manifest, m); err != nil || len(m.Files) == 0 || m.Entrypoint == "" {
		return "", "", fmt.Errorf("服务没有安装清单记录，无法导出（只有通过安装包装入的服务才能导出）")
	}

	// 收集文件：按登记顺序，磁盘上缺失的条目报错（导出必须完整）。
	var sources []pack.SourceFile
	for _, f := range m.Files {
		src := filepath.Join(svcDir, filepath.FromSlash(f.Path))
		if _, err := os.Stat(src); err != nil {
			return "", "", fmt.Errorf("登记文件缺失: %s", f.Path)
		}
		sources = append(sources, pack.SourceFile{SrcPath: src, PkgPath: f.Path, Role: f.Role, Mode: f.Mode})
	}

	// 导出文件名按规范四元组（F2）。
	name = fmt.Sprintf("%s-%s-%s-%s.cairnpkg", def.Name, def.Version, goruntime.GOOS, goruntime.GOARCH)
	outPath := filepath.Join(os.TempDir(), "cairn-export-"+name)
	if _, err := pack.Build(pack.BuildOptions{
		Name: m.Name, Version: def.Version, Os: m.Os, Arch: m.Arch,
		Entrypoint:  m.Entrypoint,
		DisplayName: m.DisplayName, Author: m.Author, Description: m.Description,
		Tags: m.Tags, ServiceType: def.ServiceType, WebUrl: m.WebUrl, ReleaseNotes: m.ReleaseNotes,
		Args: m.Args, Env: m.Env, Deps: m.Deps, Ports: m.Ports, MinDiskMB: m.MinDiskMB,
		RestartPolicy: m.RestartPolicy, HealthCheck: m.HealthCheck,
		LogPolicy: m.LogPolicy, ConfigFile: m.ConfigFile,
	}, sources, outPath); err != nil {
		return "", "", fmt.Errorf("打包失败: %w", err)
	}
	return outPath, name, nil
}
