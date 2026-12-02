# DeviceAVG

DeviceAVG 用于监控和调度 Windows、Linux 设备。Hub 汇总 Runner 的 CPU、内存、NPU 和磁盘指标，并把测试任务分配到空闲的同规格设备。

## 快速安装

### 安装 Hub

Linux 在装有 systemd、curl 和 OpenSSL 3 的机器上运行。

```bash
curl -fsSL https://github.com/aidreamwin/deviceavg/releases/latest/download/install.sh | sudo bash -s -- hub
```

Windows 在管理员 PowerShell 中运行。

```powershell
& ([scriptblock]::Create([Text.Encoding]::UTF8.GetString((Invoke-WebRequest -UseBasicParsing 'https://github.com/aidreamwin/deviceavg/releases/latest/download/install.ps1').RawContentStream.ToArray()))) -Role hub
```

首次安装按回车使用 `http://127.0.0.1:8080`。如需跨主机接入，按提示配置 HTTPS，并用设备可访问的地址打开 Hub。

首次安装成功后，终端会显示 `admin_token`。复制该令牌即可登录 Hub 控制台。

### 安装 Runner

1. 在 Hub 控制台点「接入 Runner」，选择 Windows 或 Linux。
2. 确认目标机能访问弹窗中的 Hub 地址，点击「复制安装命令」。
3. 在目标机的 Bash 或管理员 PowerShell 中粘贴并运行整条命令。安装器会选择架构并使用命令中的一次性令牌接入。

## 版本更新

在控制台的「版本更新」中点「立即更新」。Hub 和 Runner 会从 GitHub 下载匹配系统与架构的版本。[GitHub Releases](https://github.com/aidreamwin/deviceavg/releases)

## 文档

- [开发与部署](docs/development.md)
- [HTTP API](docs/api.md)
