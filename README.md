# DeviceAVG

DeviceAVG 用于监控和调度 Windows、Linux 设备。Hub 汇总 Runner 的 CPU、内存、NPU 和磁盘指标，并把测试任务分配到空闲的同规格设备。

## 快速安装

以下命令安装跟随 `main` 的预发行版。各标签版本的安装命令见对应的发布说明。[GitHub Releases](https://github.com/aidreamwin/deviceavg/releases)

### 安装 Hub

Linux 在装有 systemd 和 curl 的机器上运行。

```bash
curl -fsSL https://github.com/aidreamwin/deviceavg/releases/download/latest/install.sh | sudo bash -s -- hub
```

Windows 在管理员 PowerShell 中运行。

```powershell
& ([scriptblock]::Create([Text.Encoding]::UTF8.GetString((Invoke-WebRequest -UseBasicParsing 'https://github.com/aidreamwin/deviceavg/releases/download/latest/install.ps1').RawContentStream.ToArray()))) -Role hub
```

首次安装按回车使用默认的局域网 HTTP 监听 `0.0.0.0:8080`。本机可打开 `http://127.0.0.1:8080`，同一局域网的设备可使用终端打印的局域网地址。Windows 安装器会放行本地子网访问。跨公网访问请配置 HTTPS。

安装成功后，终端会显示 Hub 的浏览器访问地址。首次安装时还会显示用于登录的 `admin_token`。

### 安装 Runner

1. 在 Hub 控制台点「接入 Runner」，选择 Windows 或 Linux。
2. 确认目标机能访问弹窗中的 Hub 地址，点击「复制安装命令」。
3. 在目标机的 Bash 或管理员 PowerShell 中粘贴并运行整条命令。安装器会选择架构并使用命令中的一次性令牌接入。

## 版本更新

在控制台的「版本更新」中点「立即更新」。Hub 和 Runner 会从 GitHub 下载与安装渠道、系统和架构匹配的更新。[GitHub Releases](https://github.com/aidreamwin/deviceavg/releases)

## 文档

- [开发与部署](docs/development.md)
- [HTTP API](docs/api.md)
