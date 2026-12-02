# DeviceAVG

DeviceAVG 是 Go 编写的设备监控与测试调度工具。Hub 内嵌中文控制台，通过带鉴权的 HTTP API 管理 Runner、指标和任务。Runner 主动连接 Hub，采集 CPU、内存、NPU 和系统盘利用率，在设备上执行配置好的测试并回传结果。独立更新器通过本机 Unix socket 接收版本更新请求。

## 本地运行

使用 Go 1.26.5 或更新版本。Hub 和 Runner 可在 Linux 或 Windows 上直接运行。

```shell
go run ./cmd/deviceavg-hub init
go run ./cmd/deviceavg-hub serve
```

打开 `http://127.0.0.1:8080`，用 `.local/hub.json` 中的 `admin_token` 登录。点「接入 Runner」生成一次性令牌。在另一个终端运行以下命令。PowerShell 会在初始化前提示输入令牌。

```powershell
$ticket = Read-Host 'Runner enrollment token'
$ticket | go run ./cmd/deviceavg-runner init --enrollment-token-file -
Remove-Variable ticket
go run ./cmd/deviceavg-runner serve
```

在 Bash 中可用 `read -rs ticket` 读取令牌，再执行 `printf '%s\n' "$ticket" | go run ./cmd/deviceavg-runner init --enrollment-token-file -`。设备出现后，在「任务测试」运行内置的「采集设备快照」。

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

修改后重启 Runner。安装服务以 `deviceavg-runner` 账号运行，测试文件、NPU 设备节点和指标路径需对该账号可访问。

- Linux 默认探测可读取的 `/sys/class/devfreq/*npu*/load`，也识别 Rockchip 的 `/sys/kernel/debug/rknpu/load`。
- 其他驱动可配置 `percent` 读取 0–100 的标量，或者使用 `counters`。后者以 `path`、`total_path` 指定同单位的忙碌计数和总计数，并按采样间差值计算。Windows 可配置同样的文件采集源。
- 不可读取的指标显示为缺失。各 NPU 采集项通过 API 返回，控制台曲线显示其中的最高值。Hub 默认保留最近 24 小时的指标。

## GitHub Actions 发布

[发布工作流](.github/workflows/release.yml) 会在 Linux 和 Windows 校验项目。推送 `vX.Y.Z` 标签触发发布，生成 Linux amd64 和 arm64 的 Hub、Runner、更新器二进制及 tar.gz 包，并把签名和安装脚本一并传到 Release。[GitHub CLI 发布命令](https://cli.github.com/manual/gh_release_create)

在发布机生成 Ed25519 密钥。将私钥 PEM 内容配置为 GitHub 的 `release` 环境 Secret `RELEASE_SIGNING_KEY`。将公钥 `release-public.pem` 通过可信渠道分发给设备管理员。

```bash
openssl genpkey -algorithm Ed25519 -out release-private.pem
openssl pkey -in release-private.pem -pubout -out release-public.pem
```

如需在本地复现构建，使用绝对路径传入签名密钥。

```bash
bash scripts/package.sh OWNER/REPO v0.1.0 /path/to/release-private.pem
```

## Linux 一行安装

安装需要 systemd、curl、OpenSSL 3、已发布的公开 GitHub Release 和本地公钥文件。将示例中的 `OWNER/REPO` 换为发布仓库。安装器会验证清单的 Ed25519 签名及二进制的 SHA-256，然后注册组件服务和独立更新器。

**安装 Hub**。这个例子直接提供 HTTPS，供其他主机上的 Runner 接入。

```bash
repo=OWNER/REPO; installer=$(mktemp) && curl -fsSL "https://github.com/$repo/releases/latest/download/install.sh" -o "$installer" && sudo bash "$installer" hub --repo "$repo" --public-key ./release-public.pem --listen 0.0.0.0:8443 --tls-cert /path/to/fullchain.pem --tls-key /path/to/privkey.pem
```

Hub 配置在 `/etc/deviceavg/hub/config.json`，其中的 `admin_token` 用于网页登录和 API。若由 HTTPS 反向代理接入，使用默认的 `127.0.0.1:8080` 并传入 `--secure-cookie`。安装器把证书复制到 `/etc/deviceavg/hub/`，续期时同步该目录的证书和私钥并重启 Hub。

**安装 Runner**。先在控制台为该设备生成令牌，执行命令时按提示输入。

```bash
repo=OWNER/REPO; installer=$(mktemp) && curl -fsSL "https://github.com/$repo/releases/latest/download/install.sh" -o "$installer" && sudo bash "$installer" runner --repo "$repo" --public-key ./release-public.pem --hub-url https://hub.example.com:8443 --pool rk3588-rknn-2-3-2
```

无人值守安装时传入 `--enrollment-token-file`，Hub 使用私有 CA 时传入 `--ca-file`。Runner 配置在 `/etc/deviceavg/runner/config.json`。组件与更新器的日志可用以下命令查询。

```bash
journalctl -u deviceavg-hub -u deviceavg-updater@hub
journalctl -u deviceavg-runner -u deviceavg-updater@runner
```

发布更高版本后，控制台「版本更新」会显示更新器发现的版本。点击「立即更新」即可更新 Hub，或把更新安排到该 Runner 的队列。更新器校验签名和文件哈希，替换二进制并重启服务。重启失败时恢复原二进制。Hub 数据在 `/var/lib/deviceavg-hub`，Runner 状态在 `/var/lib/deviceavg-runner`。

## HTTP API

管理员请求使用 `Authorization: Bearer <admin_token>`。网页登录会创建 HttpOnly 会话 Cookie。Runner 接入后使用各自的凭据。

| 方法 | 路径 | 用途 |
| --- | --- | --- |
| GET | `/healthz` | 服务状态和版本 |
| POST | `/api/v1/enrollments` | 生成 30 分钟内可用的一次性接入令牌 |
| GET | `/api/v1/runners` | 设备、状态、支持的测试和最新指标 |
| GET | `/api/v1/runners/{id}/metrics?limit=180` | 最近的指标，按采样时间升序 |
| POST | `/api/v1/jobs` | 以 `runner_id`、`action` 和 `mode` 提交任务 |
| GET | `/api/v1/jobs?limit=40&status=queued` | 列出任务，可用 `before=<任务ID>` 翻页 |
| GET | `/api/v1/jobs/{id}` | 查询分配结果、状态及最多 32 KiB 的命令输出 |
| GET / POST | `/api/v1/updates/hub` | 查询或用 `{"version":"v0.2.0"}` 更新 Hub |
| POST | `/api/v1/runners/{id}/update` | 用同样的版本请求升级 Runner |

`mode` 取 `pool` 时 `runner_id` 是参考设备，取 `direct` 时是指定的执行设备。以下请求会把任务加入队列。

```bash
curl -fsS "$HUB_URL/api/v1/jobs" \
  -H "Authorization: Bearer $ADMIN_TOKEN" \
  -H 'Content-Type: application/json' \
  -d '{"runner_id":"000000000000000000000000","action":"npu-bench","mode":"pool"}'
```
