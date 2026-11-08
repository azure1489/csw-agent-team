# 情报收集员工作台 · 采集服务
#
# 本机 arm64 开发，生产是 agent 主机 x86_64 glibc 2.34 → 发布走 cargo-zigbuild 交叉编译。

TARGET_LINUX := x86_64-unknown-linux-gnu.2.34
BIN := csw-collector

.PHONY: check fmt fmt-check lint test build build-linux clean

## 提交前必过：格式 + lint + 测试
check: fmt-check lint test

fmt:
	cargo fmt --all

fmt-check:
	cargo fmt --all -- --check

lint:
	cargo clippy --workspace --all-targets -- -D warnings

test:
	cargo test --workspace

build:
	cargo build --workspace

## 交叉编译出生产二进制（阶段 0.2 的验证对象）
## 仓库在 FSKit 挂的 exFAT 盘上时，zig cc 并行写出的 .o 会变成全零、链接失败：
## 把 CARGO_TARGET_DIR 指到 APFS 上（例如挂一个 APFS 稀疏映像），见接续记录 §46
build-linux:
	cargo zigbuild --release --target $(TARGET_LINUX) -p $(BIN)
	@ls -lh $${CARGO_TARGET_DIR:-target}/x86_64-unknown-linux-gnu/release/$(BIN)

clean:
	cargo clean
