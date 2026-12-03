# 开发与部署

## 本地运行

使用 Go 1.26.5 或更新版本。Hub 和 Runner 可在 Linux 或 Windows 上直接运行。

```shell
go run ./cmd/deviceavg-hub init
go run ./cmd/deviceavg-hub serve
```

打开 `http://127.0.0.1:8080`，用 `.local/hub.json` 中的 `admin_token` 登录。点「接入 Runner」，展开「手动接入令牌」并复制令牌。在另一个终端运行以下命令。PowerShell 会在初始化前提示输入令牌。

```powershell
$ticket = Read-Host 'Runner enrollment token'
$ticket | go run ./cmd/deviceavg-runner init --enrollment-token-file -
Remove-Variable ticket
go run ./cmd/deviceavg-runner serve
```

在 Bash 中可用 `read -rs ticket` 读取令牌，再执行 `printf '%s\n' "$ticket" | go run ./cmd/deviceavg-runner init --enrollment-token-file -`。设备出现后，在「任务测试」运行内置的「采集设备快照」。

## 检查修改

```shell
go test ./...
go vet ./...
node --check internal/hub/web/app.js
```

Hub、Runner 和更新器的入口分别在 `cmd/deviceavg-hub`、`cmd/deviceavg-runner` 和 `cmd/deviceavg-updater`。网页资源由 Hub 内嵌在二进制中。

## Hub 服务结构

- `internal/hub` 管理 HTTP 服务生命周期、TLS、内嵌页面和数据库。
- `internal/hub/api` 使用 Gin 注册路由。`router.go` 集中声明入口，设备、接入、任务和更新处理器按功能放在各自的文件中。
- `internal/hub/api/middleware` 提供管理员鉴权、浏览器请求头校验、安全响应头和异常恢复，由 `router.go` 挂载到全局或对应路由组。
- `internal/store` 负责 SQLite 持久化和任务调度。处理器通过请求的 `context.Context` 调用它。

控制台接口在 `/api/v1` 的管理员路由组内统一处理 Bearer 和 Cookie 鉴权。Runner 使用 `/api/v1/runner` 接入和同步，由对应接口验证设备凭据。新增控制台接口时，在 `router.go` 中将入口注册到对应的资源组，并复用 `response.go` 中的 JSON 解析和错误响应。

## 同规格调度

在参与同一类 NPU 测试的 Runner 上设置相同的 `pool`。按 NPU 型号、驱动、固件及运行时版本划分组，例如 `rk3588-rknn-2-3-2`。Linux 上 Runner 从设备树或 DMI 读取整机型号，Windows 上从 BIOS 信息读取。可以用 `device_model` 为同一型号的板卡明确指定统一名称。

批量克隆 Linux 系统镜像时，每台主机需要生成自己的 `/etc/machine-id`，Hub 据此区分可独立接单的硬件。

提交任务时，在网页选择一台参考设备和测试，然后选择「同规格自动分配」。匹配要求设备组、整机型号、CPU、架构、操作系统版本、内核构建及测试定义一致。参考设备可以正忙或离线。若两台兼容设备都空闲，先向 Hub 请求任务的 Runner 领取队列中最早的兼容任务。每台主机在同一个 Hub 上同时执行一个任务，安装更新也占用这一位置。兼容设备全忙时任务继续排队。

Hub 持久化任务和实际分配的设备。Runner 领取任务后先写本机记录，再执行命令。任务执行中重启会记录为失败，避免重复运行可能仍在占用硬件的测试。已完成结果在重连后补报。请保留 Runner 数据目录，其中包含接入凭据和待补报的结果。

### 配置测试和 NPU 指标

在 Runner 的 `config.json` 或本地的 `.local/runner.json` 中补充以下字段，保留原有连接字段。命令的绝对路径、参数和超时由 Runner 本机配置。`revision` 标识模型、输入数据等测试依赖的版本，同一设备组用同一值。Runner 将命令文件内容的 SHA-256 一同纳入匹配。测试程序以前台运行，在硬件释放后结束。

```json
{
  "pool": "rk3588-rknn-2-3-2",
  "device_model": "Rock 5B",
  "sample_seconds": 5,
  "commands": [
    {
      "id": "npu-bench",
      "label": "NPU 推理测试",
      "executable": "/opt/benchmarks/npu-bench",
      "args": ["--model", "/opt/benchmarks/model.rknn"],
      "timeout_seconds": 1800,
      "revision": "model-v3"
    }
  ],
  "npu": [
    {
      "name": "rknpu",
      "format": "rockchip",
      "path": "/sys/kernel/debug/rknpu/load"
    }
  ]
}
```

修改后重启 Runner。Linux 上 Runner 以 `deviceavg-runner` 账号运行，Windows 上以带有独立服务 SID 的 LocalService 运行。测试文件、NPU 设备节点和指标路径需对相应服务账号可访问。

- Linux 默认探测可读取的 `/sys/class/devfreq/*npu*/load`，也识别 Rockchip 的 `/sys/kernel/debug/rknpu/load`。
- 其他驱动可配置 `percent` 读取 0–100 的标量，或者使用 `counters`。后者以 `path`、`total_path` 指定同单位的忙碌计数和总计数，并按采样间差值计算。Windows 可配置同样的文件采集源。
- 不可读取的指标显示为缺失。各 NPU 采集项通过 API 返回，控制台曲线显示其中的最高值。Hub 默认保留最近 24 小时的指标。

### 使用内置工具

升级 Hub 与 Runner 后，在「设备总览」选中设备并使用「设备工具」。Runner 会自动上报可用工具。Linux 使用 Bash，Windows 使用系统自带的 PowerShell。两种平台都支持列目录、读文件和写文件。

工作目录为 Runner 数据目录下的 `workspace`，首次使用时自动创建。文件工具接受相对路径。Shell 从该目录启动，并以 Runner 服务账号的权限执行。工具任务记录在「任务记录」，也可通过 HTTP API 或 MCP 调用。[调用说明](api.md#runner-工具)

## GitHub Actions 发布

推送 `main` 后，GitHub Actions 通过测试后更新 `latest` 预发行版。构建版本包含 Actions 运行编号、尝试次数和提交短哈希。推送 `vX.Y.Z` 标签后，Actions 创建对应的正式 Release。Hub 控制台生成与自身渠道一致的 Runner 安装命令，更新器也会跟随安装时的渠道。[发布工作流](../.github/workflows/release.yml)

正式版的发行包使用下表中的文件名。预发行版的文件名附带构建版本。每个包包含 Hub、Runner 和更新器。Release 还提供独立的组件二进制、SHA-256 清单和两个安装脚本。

| 平台 | amd64 | arm64 |
| --- | --- | --- |
| Linux | `deviceavg-linux-amd64.tar.gz` | `deviceavg-linux-arm64.tar.gz` |
| Windows | `deviceavg-windows-amd64.zip` | `deviceavg-windows-arm64.zip` |

发布使用 Actions 自带的 `GITHUB_TOKEN`。默认安装器和更新器从 GitHub Releases 通过 HTTPS 获取资产并验证 SHA-256。可在 GitHub 的 `release` 环境配置 `RELEASE_SIGNING_KEY` 启用 Ed25519 签名，此时 Linux 安装器需要 OpenSSL 3。签名模式下，安装器内置公钥，已安装的更新器用该公钥验证后续发行。

在本地构建时，签名密钥的绝对路径可作为第三个参数传入。

```bash
bash scripts/package.sh aidreamwin/deviceavg main-1.1-0123456789ab
bash scripts/package.sh aidreamwin/deviceavg v0.1.0
```

工作流在每个 Release 说明中生成可直接复制的安装命令。`/releases/download/latest/` 指向 `main` 的产物，`/releases/latest/download/` 指向标记为 Latest 的正式版。

## 安装配置和日志

| 内容 | Linux | Windows |
| --- | --- | --- |
| Hub 配置 | `/etc/deviceavg/hub/config.json` | `%ProgramFiles%\DeviceAVG\hub\config.json` |
| Runner 配置 | `/etc/deviceavg/runner/config.json` | `%ProgramFiles%\DeviceAVG\runner\config.json` |
| 组件日志 | `journalctl -u deviceavg-hub -u deviceavg-runner` | 组件目录下的 `data\service.log` |
| 更新器日志 | `journalctl -u deviceavg-updater@hub -u deviceavg-updater@runner` | 组件目录下的 `updater-data\service.log` |

HTTPS 反向代理可启用 Linux `--secure-cookie` 或 Windows `-SecureCookie`。无人值守安装 Runner 可传入 Linux `--enrollment-token-file` 或 Windows `-EnrollmentTokenFile`。Hub 使用私有 CA 时，对应选项为 `--ca-file` 和 `-CAFile`。
