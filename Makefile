# 积微 Cairn 控制台 —— 目标运行环境 Linux（amd64/arm64）。
# Windows（amd64）只用于开发验证（go run / 本机联调），不作为交付目标。
#
# 跨平台说明：交叉编译目标用 make 的目标级变量传递（GOOS=... go build），
# 只对当前这一条命令生效，不改写 go env（-w 会永久写入用户的全局配置，
# 中断后不再复位，用户之后的 go test 都会变成交叉编译而失败）。
# 本机是 Windows 的开发者不需要 make，直接：
#   go run . -addr 127.0.0.1:8090

BINARY  := cairn
VERSION := $(shell git describe --tags --always --dirty || echo dev)
BUILTAT := $(shell date -u +%Y-%m-%dT%H:%M:%SZ)
LDFLAGS := -s -w \
	-X github.com/jiwei-cairn/cairn-platform/internal/buildinfo.Version=$(VERSION) \
	-X github.com/jiwei-cairn/cairn-platform/internal/buildinfo.BuildTime=$(BUILTAT)
DIST    := dist
GO      := go
CGO0    := CGO_ENABLED=0

# clean 的删除命令按宿主 OS 选择（$(OS) 在 Windows 上为 Windows_NT）。
ifeq ($(OS),Windows_NT)
RMDIST := cmd /c if exist $(DIST) rmdir /s /q $(DIST)
else
RMDIST := rm -rf $(DIST)
endif

.PHONY: linux windows all run vet clean

# 交叉编译 Linux 双架构（交付物）
linux:
	$(CGO0) GOOS=linux GOARCH=amd64 go build -trimpath -ldflags "$(LDFLAGS)" -o $(DIST)/$(BINARY)-linux-amd64/$(BINARY) .
	$(CGO0) GOOS=linux GOARCH=arm64 go build -trimpath -ldflags "$(LDFLAGS)" -o $(DIST)/$(BINARY)-linux-arm64/$(BINARY) .
	@echo "Linux 双架构产物完成：$(DIST)/$(BINARY)-linux-{amd64,arm64}/"

# Windows amd64：仅供开发验证（go run 之外需要独立 exe 时使用）
windows:
	$(CGO0) GOOS=windows GOARCH=amd64 go build -trimpath -ldflags "$(LDFLAGS)" -o $(DIST)/$(BINARY)-windows-amd64/$(BINARY).exe .
	@echo "Windows 产物完成（开发验证用）：$(DIST)/$(BINARY)-windows-amd64/$(BINARY).exe"

# 全平台产物
all: linux windows

# 本机直跑（真 fork 监管引擎；数据根自动锚定，可加 -root 覆盖）
# 开发者本机联调用回环地址即可；需对外演示时自行改 -addr（V1 无认证，注意范围）。
run:
	$(GO) run . -addr 127.0.0.1:8090

# 质量门禁：vet + 双平台编译 + 单元测试（任一失败即中断）
vet:
	$(GO) vet ./...
	$(CGO0) GOOS=windows GOARCH=amd64 $(GO) build ./...
	$(CGO0) GOOS=linux GOARCH=amd64 $(GO) build ./...
	$(GO) test ./...
	@echo "质量门禁通过（vet + windows/linux 编译 + 单元测试）"

clean:
	$(RMDIST)
	@echo "已清理 $(DIST)"
