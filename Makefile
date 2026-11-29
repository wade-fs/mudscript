#backend
DATE   := $(shell date +%Y%m%d)
USER := $(shell whoami)

COMMIT := $(shell git rev-parse --short=8 HEAD)
VERSION := $(COMMIT)-$(DATE)

TOP=$(shell pwd)
OUT=$(TOP)/bin

# 🚀 智慧路徑偵測：優先使用系統環境，找不到才用預設值
DETECTED_GOROOT := $(shell go env GOROOT 2>/dev/null)
GOROOT ?= $(DETECTED_GOROOT)
ifeq ($(GOROOT),)
    GOROOT := /usr/local/go-1.26.2
endif

# 🚀 根據 GOROOT 是否存在來決定 Go 執行檔路徑
GO_EXE := $(shell if [ -f $(GOROOT)/bin/go ]; then echo $(GOROOT)/bin/go; else echo go; fi)

# 環境變數配置 (移除強制 GOROOT 以相容 CI)
GO_FLAGS := -ldflags="-s -w"
COMMON_ENV := CGO_CFLAGS="-Wno-return-local-addr"
ENVW := $(COMMON_ENV) CGO_ENABLED=1 GOOS=windows GOARCH=amd64 CC="x86_64-w64-mingw32-gcc -fno-stack-protector -D_FORTIFY_SOURCE=0 -lssp"

K8S_DOCKER_IMAGE ?= wadefs/forgotten-space:latest
K8S_DOCKERFILE ?= Dockerfile.forgotten-space
HUB_DOCKER_IMAGE ?= wadefs/mud-hub:latest
HUB_DOCKERFILE ?= Dockerfile.hub
K8S_DIR ?= $(HOME)/src/Simba/k8s
K8S_MANIFEST ?= tenants/wade/mud.yaml
K8S_HUB_MANIFEST ?= tenants/wade/hub.yaml

.PHONY: all clean clean-txt test test-go test-driver test-fs test-fsmud fsmud fsmud.exe mud mud.exe mudscript mudscript.exe run-mud run-fs push push-github k8s-build k8s-push k8s hub-build hub-push hub log

all: mud mud.exe mudscript mudscript.exe fsmud fsmud.exe

# 🚀 推送到 GitHub (乾淨的原始碼)
push-github:
	@echo "📤 Pushing to origin (GitHub)..."
	@git push origin main

# 🚀 建置、推送 K8s (Forgotten Space) Docker image 並發 PR 更新 mud.yaml
k8s-build:
	@echo "🐳 Building K8s Docker image $(K8S_DOCKER_IMAGE) using $(K8S_DOCKERFILE) (commit $(COMMIT))..."
	@docker build --build-arg MUD_COMMIT=$(COMMIT) -f $(K8S_DOCKERFILE) -t $(K8S_DOCKER_IMAGE) .

k8s-push: k8s-build
	@echo "📤 Pushing $(K8S_DOCKER_IMAGE) to Docker Hub..."
	@docker push $(K8S_DOCKER_IMAGE)

k8s: k8s-push
	@K8S_DOCKER_IMAGE="$(K8S_DOCKER_IMAGE)" \
	 K8S_DIR="$(K8S_DIR)" \
	 K8S_MANIFEST="$(K8S_MANIFEST)" \
	 MUD_COMMIT="$(COMMIT)" \
	 bash scripts/k8s-pr.sh

# 🚀 建置、推送 Hub Docker image 並發 PR 更新 hub.yaml
hub-build:
	@echo "🐳 Building Hub Docker image $(HUB_DOCKER_IMAGE) using $(HUB_DOCKERFILE) (commit $(COMMIT))..."
	@docker build --build-arg MUD_COMMIT=$(COMMIT) -f $(HUB_DOCKERFILE) -t $(HUB_DOCKER_IMAGE) .

hub-push: hub-build
	@echo "📤 Pushing $(HUB_DOCKER_IMAGE) to Docker Hub..."
	@docker push $(HUB_DOCKER_IMAGE)

hub: hub-push
	@K8S_DOCKER_IMAGE="$(HUB_DOCKER_IMAGE)" \
	 K8S_DIR="$(K8S_DIR)" \
	 K8S_MANIFEST="$(K8S_HUB_MANIFEST)" \
	 MUD_COMMIT="$(COMMIT)" \
	 bash scripts/k8s-pr.sh

clean-txt:
	@ rm -f *txt *log

push: clean-txt push-github

$(OUT):
	@mkdir -p $(OUT)

# 編譯 Linux 版本 (Go 專案位於 mudos/)
fsmud: $(OUT)
	@echo "🔨 Building $@ (Linux Standard)..."
	@cd mudos && $(GO_EXE) mod tidy && $(COMMON_ENV) $(GO_EXE) build $(GO_FLAGS) -o $(OUT)/$@ ./cmd/fsmud
	@ls -l $(OUT)/$@

mudscript: $(OUT)
	@echo "🔨 Building $@ (Linux Pure)..."
	@cd mudos && $(GO_EXE) mod tidy && $(COMMON_ENV) $(GO_EXE) build $(GO_FLAGS) -o $(OUT)/$@ ./cmd/fsmud
	@ls -l $(OUT)/$@

mud: $(OUT)
	@echo "🔨 Building $@ (Linux Multi-World Gateway)..."
	@cd mudos && $(GO_EXE) mod tidy && $(COMMON_ENV) $(GO_EXE) build $(GO_FLAGS) -o $(OUT)/$@ ./cmd/mud
	@ls -l $(OUT)/$@

# 編譯 Windows 版本 (.exe)
fsmud.exe: $(OUT)
	@echo "🔨 Building $@ (Windows Standard)..."
	@cd mudos && $(GO_EXE) mod tidy && $(ENVW) $(GO_EXE) build $(GO_FLAGS) -o $(OUT)/$@ ./cmd/fsmud
	@ls -l $(OUT)/$@

mudscript.exe: $(OUT)
	@echo "🔨 Building $@ (Windows Pure)..."
	@cd mudos && $(GO_EXE) mod tidy && $(ENVW) $(GO_EXE) build $(GO_FLAGS) -o $(OUT)/$@ ./cmd/fsmud
	@ls -l $(OUT)/$@

mud.exe: $(OUT)
	@echo "🔨 Building $@ (Windows Multi-World Gateway)..."
	@cd mudos && $(GO_EXE) mod tidy && $(ENVW) $(GO_EXE) build $(GO_FLAGS) -o $(OUT)/$@ ./cmd/mud
	@ls -l $(OUT)/$@

# 執行測試
test-go:
	@echo "🧪 Running MudOS Go unit & gateway tests..."
	@cd mudos && $(GO_EXE) test -race ./...

test-driver: mudscript
	@echo "🧪 Running MudScript Core Tests on driver in isolation..."
	@MUD_TEST_MODE=1 $(OUT)/mudscript -mudlib testlib -master master.c --hub none 2>&1 | tee test-driver.txt

test: test-driver

# 正常執行伺服器
run-mud: log
	@ [ ! -f bin/mud ] && make mud || true
	@echo "🌐 Starting MudScript Multi-World Gateway..."
	@ ./bin/mud -worlds mudlib/worlds -common mudlib/common -data data --hub none 2>&1 | tee log/run-mud.txt

# 正常執行 Legacy FS 伺服器
run-fs: log
	@ [ ! -f bin/mudscript ] && make mudscript || true
	@echo "🚀 Starting Legacy FS MudScript Server..."
	@ ./bin/mudscript -mudlib fs -master /adm/obj/master.c -legacy 2>&1 | tee log/run-fs.txt

# 執行 Legacy FS 登入測試
test-fs: log
	@echo "🧪 Running Connection & Login Test on Legacy FS..."
	@cd mudos && $(GO_EXE) run ./cmd/test-fs/main.go 2>&1 | tee ../log/test-fs.txt

# 執行 FSMUD 自動化一鍵整合測試
test-fsmud: fsmud
	@echo "🧪 Running Integration Test on FSMUD..."
	@cd mudos && $(GO_EXE) run ./cmd/test-fsmud/main.go

log:
	@mkdir -p log

clean:
	@rm -rf *.log *txt $(OUT)/*
