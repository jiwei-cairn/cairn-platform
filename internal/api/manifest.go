// manifest.go — 松散文件安装：manifest 说明 + 已上传的二进制/配置，预检后落盘建档。
//
// 与 deploy.go 的 .cairnpkg 流水线共用同一扁平目录，输入不同：
// 这里收表单上传的单个文件；包安装走升级队列（校验、停服、换文件）。
//
//	services/{os}/{arch}/{name}/bin/{binary}
//	services/{os}/{arch}/{name}/dependencies/{dll…}
//	services/{os}/{arch}/{name}/config/{conf…}
//	services/{os}/{arch}/{name}/manifest.json
//
// 工作目录固定为 data/{name}，与产物目录分开。覆盖式升级不保留多版本目录。
package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	goruntime "runtime"

	"github.com/jiwei-cairn/cairn-platform/internal/config"
	"github.com/jiwei-cairn/cairn-platform/internal/logx"
	"github.com/jiwei-cairn/cairn-platform/internal/pack"
	"github.com/jiwei-cairn/cairn-platform/internal/runtime"
	"github.com/jiwei-cairn/cairn-platform/internal/store"

	"github.com/go-chi/chi/v5"
	"gorm.io/gorm"
)

// installRoot 服务仓库根：services/{os}/{arch}，按本机平台展开。
func (s *Server) installRoot() string {
	return config.ServicesDir(goruntime.GOOS, goruntime.GOARCH)
}

// ServiceManifest 是安装包的说明文档（service manifest）。
// 字段与市场目录条目同构：一份 schema 两处消费（打包随包分发 / 市场镜像）。
type ServiceManifest struct {
	Name          string            `json:"name"`        // 唯一标识（目录名）
	DisplayName   string            `json:"displayName"` // 展示名
	Version       string            `json:"version"`     // 安装版本
	ServiceType   string            `json:"serviceType"` // native | opensource
	Author        string            `json:"author"`
	Description   string            `json:"description"`
	Tags          []string          `json:"tags"`
	Deps          []string          `json:"deps"`   // 依赖服务名（安装时解析为 id）
	Binary        string            `json:"binary"` // 包内相对路径，缺省 bin/{name}
	Args          []string          `json:"args"`
	Env           map[string]string `json:"env"`
	WorkDir       string            `json:"workDir"`
	RestartPolicy json.RawMessage   `json:"restartPolicy"`
	HealthCheck   json.RawMessage   `json:"healthCheck"`
	ConfigFile    json.RawMessage   `json:"configFile"`
	LogPolicy     json.RawMessage   `json:"logPolicy"`
	WebUrl        string            `json:"webUrl"`
	Ports         []int             `json:"ports"` // 冲突预检
	MinDiskMB     int               `json:"minDiskMB"`
	Os            string            `json:"os"`                   // 目标平台 linux|windows（空=不限；预检与本机比对）
	Arch          string            `json:"arch"`                 // 目标架构 amd64|arm|arm64（空=不限；GOARCH 命名）
	ExtraFiles    []string          `json:"extraFiles,omitempty"` // 依赖文件清单（dll/so 等，与主程序同目录落盘）
}

// installOverrides 用户在 manifest 默认之上可覆盖的运行参数（安装表单）。
type installOverrides struct {
	Args      []string          `json:"args"`
	Env       map[string]string `json:"env"`
	Enabled   *bool             `json:"enabled"`
	AutoStart bool              `json:"autoStart"`
	Priority  int               `json:"priority"`
	// LocalBinary 已上传主程序的暂存路径。安装时复制进服务目录。
	LocalBinary string `json:"localBinary"`
	// ExtraBinaries 依赖文件暂存路径（dll/so 等），复制到 dependencies/。
	ExtraBinaries []string `json:"extraBinaries"`
	// InitialConfig 初始配置暂存路径。复制到 config/，并写入 configFile.path。
	InitialConfig string `json:"initialConfig"`
}

// installRequest POST /api/services/install 请求体。
type installRequest struct {
	Manifest     ServiceManifest  `json:"manifest"`
	Overrides    installOverrides `json:"overrides"`
	PrecheckOnly bool             `json:"precheckOnly"`
	// Source 来源信封：market（市场/包安装）| manual（平台表单创建）。
	// 台账与导出说明卡时呈现来源。
	Source string `json:"source"`
}

// manifestNameRE 服务名同时充当安装目录名，收紧为安全的路径片段。
var manifestNameRE = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)

// installIssue 预检结果条目（前端展示为清单）。
type installIssue struct {
	Level string `json:"level"` // error | warn
	Item  string `json:"item"`
	Msg   string `json:"msg"`
}

// manifestSummary 从安装清单取卡片展示名（摘要）。
//
// name 是安装目录名（预检收紧为小写 ASCII 安全片段），displayName 才是
// 面向人的展示名（可中文）。历史行为把二者都当目录名用，导致中文展示名
// 无处安放；此处按 displayName → description → name 取 Summary 落库。
// description 常为整句介绍，按 40 字符截断（与表单 summary 的校验一致）。
func manifestSummary(m ServiceManifest) string {
	if s := strings.TrimSpace(m.DisplayName); s != "" {
		return truncateRunes(s, 40)
	}
	if s := strings.TrimSpace(m.Description); s != "" {
		return truncateRunes(s, 40)
	}
	return truncateRunes(strings.TrimSpace(m.Name), 40)
}

// truncateRunes 按字符（非字节）截断，避免把多字节汉字切半。
func truncateRunes(s string, max int) string {
	if utf8.RuneCountInString(s) <= max {
		return s
	}
	r := []rune(s)
	return string(r[:max])
}

// validateManifest 清单字段校验（error 级问题阻止安装）。
// 注意：只做校验，不做默认值赋值（避免 precheck 值拷贝吞掉副作用）。
func (s *Server) validateManifest(m *ServiceManifest, ov installOverrides) []installIssue {
	var issues []installIssue
	if m.Name == "" {
		issues = append(issues, installIssue{"error", "name", "服务名必填"})
	} else if !manifestNameRE.MatchString(m.Name) {
		issues = append(issues, installIssue{"error", "name", "服务名仅允许小写字母/数字/._-（最长 64）"})
	}
	if m.Version == "" {
		issues = append(issues, installIssue{"error", "version", "版本必填"})
	} else if !pack.IsSemVer(m.Version) {
		// 与安装包同一条规则：升级检查和远程升级都按语义化版本比较，
		// 版本写成「2026.1」这类格式能装上，但之后会永远提示有新版本。
		issues = append(issues, installIssue{"error", "version", "版本号须为「主版本.次版本.修订号」形式，如 1.0.0"})
	}
	if m.ServiceType == "" {
		issues = append(issues, installIssue{"error", "serviceType", "serviceType 必填（native | opensource）"})
	} else if m.ServiceType != "native" && m.ServiceType != "opensource" {
		issues = append(issues, installIssue{"error", "serviceType", "serviceType 只支持 native / opensource"})
	}
	if m.Binary == "" {
		issues = append(issues, installIssue{"warn", "binary", "未指定包内路径，将按 bin/{name} 约定落盘"})
	}
	if strings.Contains(m.Binary, "..") || filepath.IsAbs(m.Binary) {
		issues = append(issues, installIssue{"error", "binary", "binary 必须是包内相对路径"})
	}
	if err := acceptHealthCheck(m.HealthCheck); err != nil {
		issues = append(issues, installIssue{"error", "healthCheck", err.Error()})
	}
	// 与保存服务定义、安装包安装同一条规则：不认的重启模式和超出范围的数值都拒绝。
	if err := acceptRestartPolicy(m.RestartPolicy); err != nil {
		issues = append(issues, installIssue{"error", "restartPolicy", err.Error()})
	}
	for _, section := range []struct {
		name string
		raw  json.RawMessage
	}{
		{"restartPolicy", m.RestartPolicy}, {"healthCheck", m.HealthCheck}, {"logPolicy", m.LogPolicy},
	} {
		if msg := checkPolicyNumbers(section.name, section.raw); msg != "" {
			issues = append(issues, installIssue{"error", section.name, msg})
		}
	}
	// 客户端回传的暂存路径必须落在服务端上传暂存目录内：否则可把
	// data/cairn.db、系统任意文件复制进服务仓库（V1 无认证，危害放大）。
	// 基准与回传路径必须同为绝对形态再比对：开发形态（Root() 回落 CWD）下
	// UploadsDir() 返回相对路径，若只 Abs 化回传侧，合法暂存回传会被
	// filepath.Rel 误判越界（实测触发于 go run / 仓库目录直跑）。
	upBase, _ := filepath.Abs(config.UploadsDir())
	for _, f := range append([]string{ov.LocalBinary, ov.InitialConfig}, ov.ExtraBinaries...) {
		if strings.TrimSpace(f) == "" {
			continue
		}
		abs, err := filepath.Abs(f)
		if err != nil || !pathWithin(upBase, filepath.Clean(abs)) {
			issues = append(issues, installIssue{"error", "files", "上传文件路径不在暂存目录内: " + f})
		}
	}
	return issues
}

// precheck 安装预检：名称冲突 / 依赖解析 / 端口占用 / 磁盘余量 / 参数路径可解析。
// error 级问题返回 false（不可安装），warn 仅提示。
// installable 在函数末尾统一判定，确保所有追加的 issue 都能生效。
func (s *Server) precheck(m ServiceManifest, ov installOverrides) ([]installIssue, bool) {
	issues := s.validateManifest(&m, ov)
	var installable bool
	// 1) 名称冲突：同名服务已存在。
	var conflict store.Service
	if err := s.DB.First(&conflict, "name = ?", m.Name).Error; err == nil {
		issues = append(issues, installIssue{"error", "name", "服务名已被「" + conflict.Name + "」使用（先卸载或换名）"})
	}
	// 2) 依赖解析：按名找服务，缺失提示先安装。
	for _, dep := range m.Deps {
		var n int64
		s.DB.Model(&store.Service{}).Where("name = ?", dep).Count(&n)
		if n == 0 {
			issues = append(issues, installIssue{"error", "deps", "依赖「" + dep + "」未安装，请先安装依赖"})
		}
	}
	// 3) 端口占用（best-effort：试绑定成功即视为空闲）。
	for _, p := range m.Ports {
		if p <= 0 || p > 65535 {
			continue
		}
		ln, err := net.Listen("tcp", fmt.Sprintf(":%d", p))
		if err != nil {
			issues = append(issues, installIssue{"error", "ports", fmt.Sprintf("端口 %d 已被占用（请先停用占用它的系统服务）", p)})
			continue
		}
		_ = ln.Close()
	}
	// 4) 磁盘余量（minDiskMB > 0 时检查安装根所在卷）。
	if m.MinDiskMB > 0 {
		root := s.installRoot()
		_ = os.MkdirAll(root, 0o755)
		if st, err := os.Stat(root); err == nil && st.IsDir() {
			// du 余量检查依赖 syscall.Statfs（平台差异大），此处给 warn 提示。
			issues = append(issues, installIssue{"warn", "disk", fmt.Sprintf("请确认安装卷剩余空间 ≥ %d MB", m.MinDiskMB)})
		}
	}
	// 5) 平台校验：包目标平台必须与安装目录树（本机 os/arch）一致——
	// 防误装错架构包（目录树按本机展开，错架构产物无法运行）。
	if m.Os != "" && m.Os != goruntime.GOOS {
		issues = append(issues, installIssue{"error", "os",
			fmt.Sprintf("包目标平台 %s 与本机 %s 不符", m.Os, goruntime.GOOS)})
	}
	if m.Arch != "" && m.Arch != goruntime.GOARCH {
		issues = append(issues, installIssue{"error", "arch",
			fmt.Sprintf("包目标架构 %s 与本机 %s 不符", m.Arch, goruntime.GOARCH)})
	}
	// 6) 暂存文件架构校验：主程序与依赖文件按文件头（ELF/PE）判定目标平台，
	//    与本机不符即拒装（Windows 运行只收 .exe；Linux 按 amd64/arm/arm64）。
	for _, f := range append([]string{ov.LocalBinary}, ov.ExtraBinaries...) {
		if it := checkArchMatch("files", f); it != nil {
			issues = append(issues, *it)
		}
	}
	// 7) 同名 systemd 单元残留提醒（adopt 退役后的冲突防御提示）。
	if m.Name != "" && goruntime.GOOS == "linux" {
		unitPath := filepath.Join(string(filepath.Separator), "etc", "systemd", "system", m.Name+".service")
		if _, err := os.Stat(unitPath); err == nil {
			issues = append(issues, installIssue{"warn", "systemd", "检测到同名 systemd 单元 " + m.Name + ".service，建议先 disable --now 避免冲突"})
		}
	}
	// 8) 启动参数引用的文件可解析性（方案 A 预检）。
	//    规则与运行期 runtime.ResolveArgs 完全一致——预检通过即运行期能找到。
	//    安装前产物尚未落盘，故此处按「本次安装将产生的产物目录 + 数据目录」
	//    预演：InitialConfig 会落到 config/{basename}，据此推断可解析性。
	issues = append(issues, s.precheckArgPaths(m, ov)...)

	// installable 必须在本函数**所有** issue 产出之后统一判定——
	// 早期判定会让后续追加的 error 级问题（如第 8 项 args）无法阻断安装。
	installable = true
	for _, it := range issues {
		if it.Level == "error" {
			installable = false
			break
		}
	}
	return issues, installable
}

// precheckArgPaths 检查启动参数里引用的相对路径能否被解析。
//
// 为什么需要：参数写 -c ./config/x.conf 而配置文件没随包提供时，安装会成功，
// 但服务每次启动都因找不到配置而退出（现场表现为「装完起不来」）。
// 在预检阶段拦下并把可用路径说清楚，比让用户读崩溃日志划算得多。
//
// 判定依据（全部只读、不落盘）：
//   - 产物目录 = 本次安装的目标目录（可能已存在同名目录时取已存在内容）
//   - 数据目录 = data/{name}（当前存在的内容）
//   - 本次上传的 InitialConfig 将落到 config/{basename}，计入「将存在」
//
// 判据与运行期 runtime.ResolveArgs 一致：只有「两处都找不到」才阻断。
func (s *Server) precheckArgPaths(m ServiceManifest, ov installOverrides) []installIssue {
	args := m.Args
	if ov.Args != nil {
		args = ov.Args
	}
	if len(args) == 0 {
		return nil
	}
	prodDir := filepath.Join(s.installRoot(), m.Name)
	workDir := config.DataDir(m.Name)

	// 「将存在」集合：本次安装会上传的配置文件（落 config/{basename}）。
	willExist := map[string]bool{}
	if cfg := strings.TrimSpace(ov.InitialConfig); cfg != "" {
		willExist[filepath.ToSlash(filepath.Join("config", filepath.Base(cfg)))] = true
	}

	// 缺失项 = 探针结果，扣除「本次安装将提供」的部分。
	missing := runtime.MissingArgPaths(args, workDir, prodDir, true)
	var issues []installIssue
	for _, a := range missing {
		clean := filepath.ToSlash(filepath.Clean(filepath.FromSlash(a)))
		if willExist[clean] {
			continue // 本次安装会提供
		}
		issues = append(issues, installIssue{"error", "args",
			fmt.Sprintf("启动参数引用 %q 但该文件不存在：既不在数据目录 data/%s/，"+
				"也不在产物目录 config/ 下。请在上传时提供该配置文件，或修正启动参数。", a, m.Name)})
	}
	return issues
}

// InstallPrecheck POST /api/services/install：仅预检，返回问题清单与可安装结论。
func (s *Server) InstallPrecheck(w http.ResponseWriter, r *http.Request) {
	var req installRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		fail(w, http.StatusBadRequest, "JSON 解析失败: "+err.Error())
		return
	}
	issues, installable := s.precheck(req.Manifest, req.Overrides)
	ok(w, map[string]any{"issues": issues, "installable": installable})
}

// InstallService POST /api/services/install：预检 → 落盘 → 建定义与版本台账。
func (s *Server) InstallService(w http.ResponseWriter, r *http.Request) {
	var req installRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		fail(w, http.StatusBadRequest, "JSON 解析失败: "+err.Error())
		return
	}
	m := req.Manifest
	// 默认值就地补齐（落盘与建档都以补齐后的为准）。
	if strings.TrimSpace(m.Binary) == "" {
		m.Binary = filepath.Join("bin", m.Name)
		// Windows 下 exec.Command 依赖扩展名（PATHEXT 只补 .exe/.bat/…，
		// 而 manifest 里的裸名无扩展名），不补则永远找不到可执行文件。
		if goruntime.GOOS == "windows" && filepath.Ext(m.Binary) == "" {
			m.Binary += ".exe"
		}
	}
	// 本地文件入仓时保留原始扩展名（Windows .exe 等），防 exec 不识别。
	if src := strings.TrimSpace(req.Overrides.LocalBinary); src != "" && filepath.Ext(src) != "" {
		if filepath.Ext(m.Binary) == "" {
			m.Binary += filepath.Ext(src)
		}
	}
	issues, installable := s.precheck(m, req.Overrides)
	if req.PrecheckOnly {
		ok(w, map[string]any{"issues": issues, "installable": installable})
		return
	}
	if !installable {
		writeJSON(w, http.StatusConflict, map[string]any{"code": http.StatusConflict,
			"msg": "安装预检未通过", "issues": issues})
		return
	}

	// ── 落盘：{root}/{name}/ + manifest.json（扁平布局）──
	source := strings.TrimSpace(req.Source)
	if source == "" {
		source = "market"
	}
	// 安装目录不含版本层，路径恒定；
	// 服务运行数据在 data/{name}（P2），与产物目录彻底分离。
	dir := filepath.Join(s.installRoot(), m.Name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		fail(w, http.StatusInternalServerError, "创建安装目录失败: "+err.Error())
		return
	}
	manifestRaw, _ := json.Marshal(struct {
		ServiceManifest
		Source string `json:"source"`
	}{m, source})
	if err := os.WriteFile(filepath.Join(dir, "manifest.json"), manifestRaw, 0o644); err != nil {
		s.rollbackInstallDir(dir)
		fail(w, http.StatusInternalServerError, "写入 manifest.json 失败: "+err.Error())
		return
	}
	binPath := filepath.Join(dir, m.Binary)
	// 确保 bin 子目录存在。
	if err := os.MkdirAll(filepath.Dir(binPath), 0o755); err != nil {
		s.rollbackInstallDir(dir)
		fail(w, http.StatusInternalServerError, "创建产物目录失败: "+err.Error())
		return
	}
	switch {
	case strings.TrimSpace(req.Overrides.LocalBinary) != "":
		if err := copyFile(req.Overrides.LocalBinary, binPath, 0o755); err != nil {
			s.rollbackInstallDir(dir)
			fail(w, http.StatusBadRequest, "复制本地包文件失败: "+err.Error())
			return
		}
	default:
		// 没有上传主程序，也不接受用空文件冒充二进制。
		// .cairnpkg 安装走 /upgrade/local 或 /upgrade/apply。
		if _, err := os.Stat(binPath); err != nil {
			s.rollbackInstallDir(dir)
			fail(w, http.StatusBadRequest,
				"缺少安装产物：未提供 localBinary，且目录内没有 "+m.Binary+"。整包请走升级入口")
			return
		}
	}

	// ── 依赖文件：复制到 dependencies/（与 bin/ 平级，启动参数可用
	//    相对路径 dependencies/xxx.dll 引用；Windows DLL 如需自动加载，
	//    可在环境变量中追加 PATH=dependencies）──
	depDir := filepath.Join(dir, "dependencies")
	for _, extra := range req.Overrides.ExtraBinaries {
		if strings.TrimSpace(extra) == "" {
			continue
		}
		if err := os.MkdirAll(depDir, 0o755); err != nil {
			s.rollbackInstallDir(dir)
			fail(w, http.StatusInternalServerError, "创建依赖目录失败: "+err.Error())
			return
		}
		if err := copyFile(extra, filepath.Join(depDir, filepath.Base(extra)), 0o755); err != nil {
			s.rollbackInstallDir(dir)
			fail(w, http.StatusBadRequest, "复制依赖文件失败: "+err.Error())
			return
		}
		m.ExtraFiles = append(m.ExtraFiles, filepath.Base(extra))
	}
	// ── 初始配置文件：复制到 config/ 并自动填 configFile.path ──
	cfgPath := ""
	if cfg := strings.TrimSpace(req.Overrides.InitialConfig); cfg != "" {
		confDir := filepath.Join(dir, "config")
		if err := os.MkdirAll(confDir, 0o755); err != nil {
			s.rollbackInstallDir(dir)
			fail(w, http.StatusInternalServerError, "创建配置目录失败: "+err.Error())
			return
		}
		if err := copyFile(cfg, filepath.Join(confDir, filepath.Base(cfg)), 0o644); err != nil {
			s.rollbackInstallDir(dir)
			fail(w, http.StatusBadRequest, "复制配置文件失败: "+err.Error())
			return
		}
		// configFile.path 的语义是「相对服务根的包内路径」（如 config/x.conf），
		// 与包格式 files[].path 一致。
		cfgPath = filepath.ToSlash(filepath.Join("config", filepath.Base(cfg)))
	}
	// 工作目录 = 数据目录（data/{name}）：升级覆盖产物目录时，服务运行
	// 产生的 .db/.log 等过程文件不受影响（decisions.md E2/P2）。
	m.WorkDir = config.DataDir(m.Name)

	dependsOn, depErr := s.resolveDeps(m.Deps, 0)
	if depErr != nil {
		s.rollbackInstallDir(dir)
		writeJSON(w, http.StatusBadRequest, map[string]any{
			"code": http.StatusBadRequest,
			"msg":  depErr.Error(),
			"issues": []installIssue{
				{"error", "deps", depErr.Error()},
			},
		})
		return
	}

	// ── Service 定义（统一 managed：无 unitName，全由平台定义） ──
	enabled := req.Overrides.Enabled == nil || *req.Overrides.Enabled
	args := m.Args
	if req.Overrides.Args != nil {
		args = req.Overrides.Args
	}
	env := m.Env
	if req.Overrides.Env != nil {
		env = req.Overrides.Env
	}
	def := store.Service{
		Name: m.Name, Version: m.Version, Summary: manifestSummary(m), ServiceType: m.ServiceType, WebUrl: strings.TrimSpace(m.WebUrl),
		ExePath: binPath, WorkDir: m.WorkDir,
		Args: mustJSON(nonNil(args)), Env: mustJSON(env), DependsOn: mustJSON(dependsOn),
		Enabled: enabled, AutoStart: req.Overrides.AutoStart,
		Priority:    req.Overrides.Priority,
		InstalledAt: time.Now(),
	}
	def.RestartPolicy, def.HealthCheck, def.ConfigFile, def.LogPolicy = defaultPolicyBlobs()
	if cfgPath != "" {
		// 上传的初始配置自动接管 configFile.path（M3 编辑/校验/生效链路的锚点）。
		def.ConfigFile = configFileBlob(cfgPath)
	}
	if len(m.RestartPolicy) > 0 && string(m.RestartPolicy) != "null" {
		def.RestartPolicy = datatypesJSON(m.RestartPolicy)
	}
	if len(m.HealthCheck) > 0 && string(m.HealthCheck) != "null" {
		def.HealthCheck = datatypesJSON(m.HealthCheck)
	}
	if len(m.ConfigFile) > 0 && string(m.ConfigFile) != "null" {
		def.ConfigFile = datatypesJSON(m.ConfigFile)
	}
	if len(m.LogPolicy) > 0 && string(m.LogPolicy) != "null" {
		def.LogPolicy = datatypesJSON(m.LogPolicy)
	}
	// ── DB 落库：覆盖式布局下版本即 Service 行的字段（P4：无多版本台账）──
	// 存档的清单与安装包装入的服务同一格式：逐文件登记路径、校验值和大小。
	// 导出、发布、远程升级都依赖这份清单；只存表单里的说明卡的话，
	// 经表单装进来的服务这几件事都做不了。
	full, err := buildInstalledManifest(dir, &m, def.ExePath)
	if err != nil {
		s.rollbackInstallDir(dir)
		fail(w, http.StatusInternalServerError, "生成安装清单失败: "+err.Error())
		return
	}
	manifestBytes, err := json.Marshal(full)
	if err != nil {
		s.rollbackInstallDir(dir)
		fail(w, http.StatusInternalServerError, "生成安装清单失败: "+err.Error())
		return
	}
	def.Manifest = datatypesJSON(manifestBytes)
	if err := s.DB.Save(&def).Error; err != nil {
		s.rollbackInstallDir(dir)
		fail(w, http.StatusInternalServerError, "保存服务定义失败: "+err.Error())
		return
	}

	if s.Defs != nil {
		s.Defs.OnDefsSaved(def)
	}
	// 数据目录随装创建（空目录即可，服务自行填充）。
	if err := os.MkdirAll(m.WorkDir, 0o755); err != nil {
		logx.Module("api").Warn("创建数据目录失败", "dir", m.WorkDir, "err", err)
	}
	// 清理本次安装引用的上传暂存目录（防磁盘累积）。
	s.cleanUploads(req.Overrides)
	logx.Module("api").Info("安装服务", "id", def.ID, "name", def.Name, "version", m.Version, "dir", dir, "source", source)
	ok(w, map[string]any{"id": def.ID, "dir": dir, "issues": issues})
}

// cleanUploads 安装完成后清理引用的上传暂存目录（尽力而为，失败仅日志）。
//
// 前缀基准必须用 config.UploadsDir() 实际值：生产形态下数据根是绝对路径
// （--root / CAIRN_ROOT / exec 目录），原先拿相对 "data/uploads" 比对恒为 false，
// 清理从未生效（仅 go run 的 CWD 形态碰巧成立）。
func (s *Server) cleanUploads(ov installOverrides) {
	base := filepath.Clean(config.UploadsDir())
	dirs := map[string]bool{}
	for _, p := range append([]string{ov.LocalBinary, ov.InitialConfig}, ov.ExtraBinaries...) {
		if p == "" {
			continue
		}
		d := filepath.Clean(filepath.Dir(p))
		if pathWithin(base, d) {
			dirs[d] = true
		}
	}
	for d := range dirs {
		if err := os.RemoveAll(d); err != nil {
			logx.Module("api").Warn("清理上传暂存失败", "dir", d, "err", err)
		}
	}
}

// pathWithin 判断 child 是否位于 parent 之内（含相等）。两者均应已 Clean。
// 用 filepath.Rel 而非字符串前缀，避免 "/a/bc" 被误判为 "/a/b" 的子路径。
func pathWithin(parent, child string) bool {
	rel, err := filepath.Rel(parent, child)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
}

// ExportManifest GET /api/services/{id}/manifest：导出服务说明卡（manifest）。
// 内容就是安装时记录的清单快照。没有快照的服务不是经安装包装进来的，
// 无法导出说明卡。用途：提交开放平台上架 / 备份 / 跨设备迁移。
func (s *Server) ExportManifest(w http.ResponseWriter, r *http.Request) {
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
	var out json.RawMessage
	if len(def.Manifest) == 0 || json.Unmarshal(def.Manifest, &out) != nil {
		fail(w, http.StatusConflict, "服务没有安装清单记录，无法导出说明卡（只有通过安装包装入的服务才能导出）")
		return
	}
	ok(w, map[string]any{"manifest": &out, "version": def.Version, "origin": "installed"})
}

// buildInstalledManifest 按落盘后的服务目录生成与安装包同格式的清单。
//
// 逐文件登记路径、sha256 和大小；目录本身与 manifest.json 不计入。
// 角色：主程序是 binary，config/ 下的是 config，其余（dependencies/ 等）是 dependency。
// 表单里填写的启动参数、环境变量和各项运行策略原样带入。
func buildInstalledManifest(dir string, m *ServiceManifest, exePath string) (*pack.Manifest, error) {
	entry := ""
	if exePath != "" {
		if rel, err := filepath.Rel(dir, exePath); err == nil {
			entry = filepath.ToSlash(rel)
		}
	}
	var files []pack.FileEntry
	err := filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		if !d.Type().IsRegular() {
			return fmt.Errorf("服务目录里有不支持的文件类型: %s", d.Name())
		}
		rel, err := filepath.Rel(dir, p)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if rel == "manifest.json" {
			return nil
		}
		sum, size, err := pack.HashFile(p)
		if err != nil {
			return err
		}
		role := pack.RoleDependency
		switch {
		case rel == entry:
			role = pack.RoleBinary
		case strings.HasPrefix(rel, "config/"):
			role = pack.RoleConfig
		}
		mode := "0644"
		if info, err := d.Info(); err == nil {
			mode = fmt.Sprintf("%04o", info.Mode().Perm())
		}
		files = append(files, pack.FileEntry{Path: rel, Sha256: sum, SizeBytes: size, Mode: mode, Role: role})
		return nil
	})
	if err != nil {
		return nil, err
	}
	if entry == "" {
		return nil, fmt.Errorf("找不到主程序")
	}
	return &pack.Manifest{
		Schema:         pack.SchemaVersion,
		Name:           m.Name,
		Version:        m.Version,
		Os:             goruntime.GOOS,
		Arch:           goruntime.GOARCH,
		Entrypoint:     entry,
		DisplayName:    m.DisplayName,
		Author:         m.Author,
		Description:    m.Description,
		Tags:           m.Tags,
		WebUrl:         m.WebUrl,
		Args:           m.Args,
		Env:            m.Env,
		Deps:           m.Deps,
		Ports:          m.Ports,
		MinDiskMB:      m.MinDiskMB,
		RestartPolicy:  m.RestartPolicy,
		HealthCheck:    m.HealthCheck,
		LogPolicy:      m.LogPolicy,
		ConfigFile:     m.ConfigFile,
		ServiceType:    m.ServiceType,
		Files:          files,
		TotalSizeBytes: totalSize(files),
	}, nil
}

func totalSize(files []pack.FileEntry) (n int64) {
	for _, f := range files {
		n += f.SizeBytes
	}
	return n
}

// rollbackInstallDir 安装失败时清理本次创建的服务目录，
// 避免「目录已落盘但 DB 无记录」挡住重装。
func (s *Server) rollbackInstallDir(dir string) {
	if dir == "" {
		return
	}
	// 只删本次目录，不触碰 services 根。
	if err := os.RemoveAll(dir); err != nil {
		logx.Module("api").Warn("回滚安装目录失败", "dir", dir, "err", err)
	}
}

// copyFile 复制文件并设定权限（本地包安装路径）。
func copyFile(src, dst string, perm os.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	st, err := in.Stat()
	if err != nil {
		return err
	}
	if !st.Mode().IsRegular() {
		return fmt.Errorf("不是普通文件: %s", src)
	}
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, perm)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	if cerr := out.Close(); err == nil {
		err = cerr // io.Copy 成功但 Close 失败（如磁盘满）也要向上报错
	}
	return err
}
