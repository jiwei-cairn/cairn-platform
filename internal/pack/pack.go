// Package pack 是 .cairnpkg / .cairnproduct 的格式、清单和打包。
// 暂时放在本程序里。Hub 与平台各有一份，成熟后再抽成独立包。
package pack

import (
	"archive/zip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

const SchemaVersion = 1

const (
	RoleBinary     = "binary"
	RoleDependency = "dependency"
	RoleConfig     = "config"
	RoleData       = "data"
)

var namePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)

// maxFiles 单个包允许的最大文件数（防「海量小文件」撑爆内存与 inode）。
const maxFiles = 20000

// maxManifestBytes manifest.json 的读取上限。
const maxManifestBytes = 1 << 20

// maxTotalBytes 单个包解压后的总大小上限（防解压炸弹写满数据盘）。
const maxTotalBytes = 8 << 30

// FileEntry 包内一个文件。
type FileEntry struct {
	Path      string `json:"path"`
	Sha256    string `json:"sha256"`
	SizeBytes int64  `json:"sizeBytes"`
	Mode      string `json:"mode,omitempty"`
	Role      string `json:"role"`
}

// Manifest 服务包清单。
type Manifest struct {
	Schema             int               `json:"schema"`
	Name               string            `json:"name"`
	Version            string            `json:"version"`
	Os                 string            `json:"os"`
	Arch               string            `json:"arch"`
	Entrypoint         string            `json:"entrypoint"`
	TotalSizeBytes     int64             `json:"totalSizeBytes,omitempty"`
	Files              []FileEntry       `json:"files"`
	DisplayName        string            `json:"displayName,omitempty"`
	Author             string            `json:"author,omitempty"`
	Description        string            `json:"description,omitempty"`
	Tags               []string          `json:"tags,omitempty"`
	WebUrl             string            `json:"webUrl,omitempty"`
	ReleaseNotes       string            `json:"releaseNotes,omitempty"`
	ServiceType        string            `json:"serviceType,omitempty"`
	Args               []string          `json:"args,omitempty"`
	Env                map[string]string `json:"env,omitempty"`
	Deps               []string          `json:"deps,omitempty"`
	Ports              []int             `json:"ports,omitempty"`
	MinDiskMB          int               `json:"minDiskMB,omitempty"`
	MinPlatformVersion string            `json:"minPlatformVersion,omitempty"`
	RestartPolicy      json.RawMessage   `json:"restartPolicy,omitempty"`
	HealthCheck        json.RawMessage   `json:"healthCheck,omitempty"`
	LogPolicy          json.RawMessage   `json:"logPolicy,omitempty"`
	ConfigFile         json.RawMessage   `json:"configFile,omitempty"`
	Signature          json.RawMessage   `json:"signature,omitempty"`
}

// Validate 校验清单字段。不读 zip 内容。
func (m *Manifest) Validate() error {
	if m == nil {
		return fmt.Errorf("清单为空")
	}
	if m.Schema != SchemaVersion {
		return fmt.Errorf("不支持的 schema %d", m.Schema)
	}
	if !namePattern.MatchString(m.Name) {
		return fmt.Errorf("服务名不合法")
	}
	if !IsSemVer(m.Version) {
		return fmt.Errorf("版本不是语义化版本")
	}
	switch m.Os {
	case "linux", "windows":
	default:
		return fmt.Errorf("os 必须是 linux 或 windows")
	}
	switch m.Arch {
	case "amd64", "arm64", "arm":
	default:
		return fmt.Errorf("arch 必须是 amd64、arm64 或 arm")
	}
	if m.Entrypoint == "" || !safeRel(m.Entrypoint) {
		return fmt.Errorf("entrypoint 不合法")
	}
	if len(m.Files) == 0 {
		return fmt.Errorf("files 为空")
	}
	seen := map[string]bool{}
	var total int64
	hasEntry := false
	for _, f := range m.Files {
		if !safeRel(f.Path) || len(f.Path) > 255 {
			return fmt.Errorf("文件路径不合法: %s", f.Path)
		}
		if seen[f.Path] {
			return fmt.Errorf("文件路径重复: %s", f.Path)
		}
		seen[f.Path] = true
		if len(f.Sha256) != 64 {
			return fmt.Errorf("sha256 不合法: %s", f.Path)
		}
		if f.SizeBytes < 0 {
			return fmt.Errorf("文件大小不合法: %s", f.Path)
		}
		switch f.Role {
		case RoleBinary, RoleDependency, RoleConfig, RoleData:
		default:
			return fmt.Errorf("文件角色不合法: %s", f.Path)
		}
		// 权限在打开包时就检查：写错的话主程序会没有执行位，安装显示成功但服务起不来。
		if f.Mode != "" {
			if _, err := parseMode(f.Mode); err != nil {
				return fmt.Errorf("文件权限不合法: %s（%s）: %w", f.Path, f.Mode, err)
			}
		}
		if f.Path == m.Entrypoint {
			if f.Role != RoleBinary {
				return fmt.Errorf("entrypoint 的角色必须是 binary")
			}
			hasEntry = true
		}
		total += f.SizeBytes
	}
	if !hasEntry {
		return fmt.Errorf("files 中没有 entrypoint")
	}
	if m.TotalSizeBytes != 0 && m.TotalSizeBytes != total {
		return fmt.Errorf("totalSizeBytes 与 files 之和不符")
	}
	if total > maxTotalBytes {
		return fmt.Errorf("包总大小 %d 字节超过上限 %d", total, maxTotalBytes)
	}
	return nil
}

// SourceFile 打包时的一个源文件。
type SourceFile struct {
	SrcPath string
	PkgPath string
	Role    string
	Mode    string
}

// BuildOptions 打包参数。未填的展示字段留空。
type BuildOptions struct {
	Name               string
	Version            string
	Os                 string
	Arch               string
	Entrypoint         string
	DisplayName        string
	Author             string
	Description        string
	Tags               []string
	ServiceType        string
	WebUrl             string
	ReleaseNotes       string
	Args               []string
	Env                map[string]string
	Deps               []string
	Ports              []int
	MinDiskMB          int
	MinPlatformVersion string
	RestartPolicy      json.RawMessage
	HealthCheck        json.RawMessage
	LogPolicy          json.RawMessage
	ConfigFile         json.RawMessage
}

// Build 写出 .cairnpkg。manifest.json 是第一个条目。返回整包 sha256。
func Build(opt BuildOptions, files []SourceFile, outPath string) (string, error) {
	if len(files) == 0 {
		return "", fmt.Errorf("没有要打包的文件")
	}
	m := &Manifest{
		Schema: SchemaVersion, Name: opt.Name, Version: opt.Version,
		Os: opt.Os, Arch: opt.Arch, Entrypoint: strings.ReplaceAll(opt.Entrypoint, `\`, "/"),
		DisplayName: opt.DisplayName, Author: opt.Author, Description: opt.Description,
		Tags: opt.Tags, ServiceType: opt.ServiceType, WebUrl: opt.WebUrl, ReleaseNotes: opt.ReleaseNotes,
		Args: opt.Args, Env: opt.Env, Deps: opt.Deps, Ports: opt.Ports, MinDiskMB: opt.MinDiskMB,
		MinPlatformVersion: opt.MinPlatformVersion,
		RestartPolicy:      opt.RestartPolicy, HealthCheck: opt.HealthCheck,
		LogPolicy: opt.LogPolicy, ConfigFile: opt.ConfigFile,
	}
	var total int64
	for _, f := range files {
		pkgPath := strings.ReplaceAll(f.PkgPath, `\`, "/")
		sum, size, err := HashFile(f.SrcPath)
		if err != nil {
			return "", fmt.Errorf("读取 %s: %w", f.SrcPath, err)
		}
		role := f.Role
		if role == "" {
			if pkgPath == m.Entrypoint {
				role = RoleBinary
			} else {
				role = RoleDependency
			}
		}
		mode := f.Mode
		if mode == "" {
			if role == RoleBinary {
				mode = "0755"
			} else {
				mode = "0644"
			}
		}
		m.Files = append(m.Files, FileEntry{Path: pkgPath, Sha256: sum, SizeBytes: size, Mode: mode, Role: role})
		total += size
	}
	m.TotalSizeBytes = total
	if err := m.Validate(); err != nil {
		return "", err
	}
	raw, err := json.Marshal(m)
	if err != nil {
		return "", err
	}
	fw, err := os.Create(outPath)
	if err != nil {
		return "", err
	}
	zw := zip.NewWriter(fw)
	mh := &zip.FileHeader{Name: "manifest.json", Method: zip.Deflate}
	mh.SetMode(0o644)
	mw, err := zw.CreateHeader(mh)
	if err != nil {
		zw.Close()
		fw.Close()
		return "", err
	}
	if _, err := mw.Write(raw); err != nil {
		zw.Close()
		fw.Close()
		return "", err
	}
	for _, f := range files {
		src, err := os.Open(f.SrcPath)
		if err != nil {
			zw.Close()
			fw.Close()
			return "", err
		}
		pkgPath := strings.ReplaceAll(f.PkgPath, `\`, "/")
		h := &zip.FileHeader{Name: pkgPath, Method: zip.Deflate}
		h.SetMode(0o644)
		w, err := zw.CreateHeader(h)
		if err != nil {
			src.Close()
			zw.Close()
			fw.Close()
			return "", err
		}
		if _, err := io.Copy(w, src); err != nil {
			src.Close()
			zw.Close()
			fw.Close()
			return "", err
		}
		src.Close()
	}
	if err := zw.Close(); err != nil {
		fw.Close()
		return "", err
	}
	if err := fw.Close(); err != nil {
		return "", err
	}
	sum, _, err := HashFile(outPath)
	return sum, err
}

// Package 已打开的服务包。
type Package struct {
	Manifest *Manifest
	z        *zip.ReadCloser
}

// Open 打开并校验 .cairnpkg：首条目是 manifest，字段合法，文件哈希与清单一致。
func Open(pkgPath string) (*Package, error) {
	z, err := zip.OpenReader(pkgPath)
	if err != nil {
		return nil, err
	}
	fail := func(err error) (*Package, error) {
		z.Close()
		return nil, err
	}
	if len(z.File) == 0 || z.File[0].Name != "manifest.json" {
		return fail(fmt.Errorf("manifest.json 不是首条目"))
	}
	rc, err := z.File[0].Open()
	if err != nil {
		return fail(err)
	}
	data, err := io.ReadAll(io.LimitReader(rc, maxManifestBytes))
	rc.Close()
	if err != nil {
		return fail(err)
	}
	m := new(Manifest)
	if err := json.Unmarshal(data, m); err != nil {
		return fail(err)
	}
	if err := m.Validate(); err != nil {
		return fail(err)
	}
	// 文件数上限：清单条目数在解包前即可判定，避免海量条目占满内存与句柄。
	if len(m.Files) > maxFiles {
		return fail(fmt.Errorf("包内文件数 %d 超过上限 %d", len(m.Files), maxFiles))
	}
	listed := map[string]FileEntry{}
	for _, f := range m.Files {
		listed[f.Path] = f
	}
	seen := map[string]bool{}
	for _, zf := range z.File[1:] {
		name := strings.ReplaceAll(zf.Name, `\`, "/")
		if name == "" || strings.HasSuffix(name, "/") {
			continue
		}
		if !safeRel(name) {
			return fail(fmt.Errorf("包内路径不合法: %s", name))
		}
		// 只接受普通文件：符号链接会被当成普通文件写出（内容是链接目标路径），
		// 不检查类型就不会报错。在还没写出任何文件的时候拦下。
		if !zf.Mode().IsRegular() {
			return fail(fmt.Errorf("包内条目不是普通文件（不接受符号链接、目录等）: %s", name))
		}
		f, ok := listed[name]
		if !ok {
			return fail(fmt.Errorf("包内文件未在清单登记: %s", name))
		}
		sum, size, err := hashZip(zf)
		if err != nil {
			return fail(err)
		}
		if sum != f.Sha256 || size != f.SizeBytes {
			return fail(fmt.Errorf("文件内容与清单不符: %s", name))
		}
		seen[name] = true
	}
	for p := range listed {
		if !seen[p] {
			return fail(fmt.Errorf("清单文件不在包内: %s", p))
		}
	}
	return &Package{Manifest: m, z: z}, nil
}

// Close 关闭 zip。
func (p *Package) Close() error {
	if p == nil || p.z == nil {
		return nil
	}
	return p.z.Close()
}

// ExtractTo 把包里清单登记过的文件解到 dest，写出时再次核对 sha256 和大小。
// manifest.json 不写出：服务目录里不留安装包的清单副本。
func (p *Package) ExtractTo(dest string) error {
	if p == nil || p.z == nil || p.Manifest == nil {
		return fmt.Errorf("包未打开")
	}
	if err := os.MkdirAll(dest, 0o755); err != nil {
		return err
	}
	listed := make(map[string]FileEntry, len(p.Manifest.Files))
	for _, f := range p.Manifest.Files {
		listed[f.Path] = f
	}
	for _, zf := range p.z.File {
		name := strings.ReplaceAll(zf.Name, `\`, "/")
		entry, ok := listed[name]
		if !ok {
			continue // manifest.json 与目录条目不在清单里，跳过
		}
		if !safeRel(name) {
			return fmt.Errorf("包内路径不合法: %s", name)
		}
		outPath := filepath.Join(dest, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(outPath), 0o755); err != nil {
			return err
		}
		rc, err := zf.Open()
		if err != nil {
			return err
		}
		sum, size, err := writeHashed(outPath, rc)
		rc.Close()
		if err != nil {
			return err
		}
		if sum != entry.Sha256 || size != entry.SizeBytes {
			return fmt.Errorf("解包后内容与清单不符: %s", name)
		}
		mode := os.FileMode(0o644)
		if entry.Mode != "" {
			parsed, perr := parseMode(entry.Mode)
			if perr != nil {
				// 不能悄悄退回 0644：主程序会因此没有执行位，安装显示成功但服务起不来。
				return fmt.Errorf("文件权限不合法: %s（%s）", name, entry.Mode)
			}
			mode = parsed
		}
		_ = os.Chmod(outPath, mode)
	}
	for pathName := range listed {
		if _, err := os.Stat(filepath.Join(dest, filepath.FromSlash(pathName))); err != nil {
			return fmt.Errorf("清单文件未解出: %s", pathName)
		}
	}
	return nil
}

// HashFile 返回文件的小写十六进制 SHA-256 与字节数。
func HashFile(path string) (sum string, size int64, err error) {
	f, err := os.Open(path)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	return hashReader(f)
}

// hashReader 返回从 r 读到的全部内容的 SHA-256 与字节数。
func hashReader(r io.Reader) (string, int64, error) {
	h := sha256.New()
	n, err := io.Copy(h, r)
	if err != nil {
		return "", 0, err
	}
	return hex.EncodeToString(h.Sum(nil)), n, nil
}

// writeHashed 把 r 写入 outPath，同时返回写入内容的 SHA-256 与字节数。
func writeHashed(outPath string, r io.Reader) (string, int64, error) {
	f, err := os.OpenFile(outPath, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644)
	if err != nil {
		return "", 0, err
	}
	sum, size, err := hashReader(io.TeeReader(r, f))
	if cerr := f.Close(); err == nil {
		err = cerr // 写成功但关闭失败（如磁盘满）也要向上报错
	}
	return sum, size, err
}

// parseMode 解析八进制权限串。只保留属主、组、其他的读写执行位：
// 4755 这类带特殊权限位的值会让平台以 root 运行时解出带 setuid 的文件。
func parseMode(s string) (os.FileMode, error) {
	v, err := strconv.ParseUint(strings.TrimSpace(s), 8, 32)
	if err != nil {
		return 0, err
	}
	if v&^0o777 != 0 {
		return 0, fmt.Errorf("只能包含读写执行位（0–777）")
	}
	return os.FileMode(v), nil
}

// hashZip 返回压缩包条目解压后内容的 SHA-256 与字节数。
func hashZip(zf *zip.File) (string, int64, error) {
	rc, err := zf.Open()
	if err != nil {
		return "", 0, err
	}
	defer rc.Close()
	return hashReader(rc)
}
func safeRel(p string) bool {
	p = strings.ReplaceAll(p, `\`, "/")
	if p == "" || path.IsAbs(p) || strings.HasPrefix(p, "/") {
		return false
	}
	// 只拦盘符位置不够：Windows 上 "bin/x:$DATA" 打开的是 x 的备用数据流，
	// 写出的内容不受清单校验约束（清单登记的是带冒号的那个名字）。
	// 冒号一律拒绝；末尾点/空格会被 Win32 路径归一化吞掉，同样拒绝。
	for _, part := range strings.Split(p, "/") {
		if part == "" || part == "." || part == ".." {
			return false
		}
		if strings.ContainsAny(part, ":*?\"<>|") || strings.HasSuffix(part, " ") || strings.HasSuffix(part, ".") {
			return false
		}
		if isWindowsDeviceName(part) {
			return false
		}
	}
	return true
}

// isWindowsDeviceName 判断路径段是否为 Windows 保留设备名（CON、NUL 等，
// 含 "CON.txt" 这类扩展名形态）。
func isWindowsDeviceName(part string) bool {
	base := strings.ToUpper(part)
	if i := strings.IndexByte(base, '.'); i >= 0 {
		base = base[:i]
	}
	switch base {
	case "CON", "PRN", "AUX", "NUL",
		"COM1", "COM2", "COM3", "COM4", "COM5", "COM6", "COM7", "COM8", "COM9",
		"LPT1", "LPT2", "LPT3", "LPT4", "LPT5", "LPT6", "LPT7", "LPT8", "LPT9":
		return true
	}
	return false
}
